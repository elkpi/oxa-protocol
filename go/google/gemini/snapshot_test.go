package gemini

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// 成功提交只保留去重集合，不应再为已提交的 key 保存撤销记录。
func TestStreamJournalEndsWithChunk(t *testing.T) {
	d := NewStreamDecoder()
	checkJournal := func() {
		t.Helper()
		if len(d.setAdds) != 0 {
			t.Errorf("retained %d journal entries across Feed calls", len(d.setAdds))
		}
		for _, entry := range d.setAdds[:cap(d.setAdds)] {
			if entry.key != "" {
				t.Errorf("journal still references %q", entry.key)
				break
			}
		}
	}
	feedChunk(t, d, `{"candidates":[{"content":{"parts":[{"functionCall":{"id":"a","name":"f"}}]}}]}`)
	checkJournal()
	feedChunk(t, d, `{"candidates":[{"content":{"parts":[{"text":"x","vendor":1}]}}]}`)
	checkJournal()
	before := d.Losses()
	if len(before) != 1 || before[0].Field != "vendor" {
		t.Fatalf("first losses = %+v", before)
	}
	// 先追加一个完整调用、一个不支持的调用和一个新 loss，然后用已提交的 ID 触发回滚。
	bad := `{"candidates":[{"content":{"parts":[{"functionCall":{"id":"b","name":"g"}},{"functionCall":{"id":"c","name":"h","partialArgs":[]}},{"text":"ignored","other":1},{"functionCall":{"id":"a","name":"f"}}]}}]}`
	if events, err := d.FeedJSON([]byte(bad)); err == nil || len(events) != 0 || !reflect.DeepEqual(d.Losses(), before) {
		t.Fatalf("failed chunk: err=%v events=%v losses=%v", err, events, d.Losses())
	}
	checkJournal()
	// 重试时 b、c 均应可用，旧 vendor 不重复报损，新 other 不能被吞掉。
	events := feedChunk(t, d, `{"candidates":[{"content":{"parts":[{"functionCall":{"id":"b","name":"g"}},{"functionCall":{"id":"c","name":"h"}},{"text":"y","vendor":1,"other":1}]},"finishReason":"STOP"}]}`)
	checkJournal()
	if got := d.Losses(); len(got) != 2 || got[1].Field != "other" {
		t.Fatalf("retried losses = %+v", got)
	}
	var ids []string
	for _, ev := range events {
		if start, ok := ev.(ir.ContentBlockStart); ok {
			if tool, ok := start.Block.(ir.ToolUseBlock); ok {
				ids = append(ids, tool.ID)
			}
		}
	}
	if !reflect.DeepEqual(ids, []string{"a", "b", "c"}) {
		t.Fatalf("replayed calls = %v", ids)
	}
}

func BenchmarkStreamBufferedCalls(b *testing.B) {
	for _, count := range []int{16, 256} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			chunks := make([]Response, count)
			for i := range chunks {
				call := &FunctionCall{ID: strconv.Itoa(i), Name: "f"}
				content := &Content{Parts: []Part{{FunctionCall: call}}}
				chunks[i].Candidates = []Candidate{{Content: content}}
			}
			stop := &Response{Candidates: []Candidate{{FinishReason: "STOP"}}}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				d := NewStreamDecoder()
				for j := range chunks {
					if _, err := d.Feed(&chunks[j]); err != nil {
						b.Fatal(err)
					}
				}
				events, err := d.Feed(stop)
				if err != nil || len(events) != 3*count+2 || len(d.Losses()) != 0 {
					b.Fatalf("terminal events=%d losses=%v err=%v", len(events), d.Losses(), err)
				}
			}
		})
	}
}

// TestGeminiStreamSnapshotRestoreRollsBackSetMembership pins the rollback
// contract of snapshot/restore (spec/20 §2.6): a failed chunk commits nothing,
// and restoring a snapshot leaves the decoder exactly as it was, including the
// members of its sets. Members that existed before the snapshot stay; members
// added after it are gone.
func TestGeminiStreamSnapshotRestoreRollsBackSetMembership(t *testing.T) {
	d := NewStreamDecoder()
	d.skippedCalls["before"] = true
	d.usedCallIDs["call-before"] = true
	d.lossSeen["before"] = true
	d.losses = append(d.losses, ir.Loss{Path: "candidates[0].before"})
	d.bufferedCalls = append(d.bufferedCalls, bufferedCall{call: ir.ToolUseBlock{ID: "call-before"}})
	wantSkipped := cloneStringSet(d.skippedCalls)
	wantUsed := cloneStringSet(d.usedCallIDs)
	wantSeen := cloneStringSet(d.lossSeen)
	wantLosses := append([]ir.Loss(nil), d.losses...)
	wantBuffered := append([]bufferedCall(nil), d.bufferedCalls...)

	s := d.snapshot()

	// What feed does while processing a chunk that later fails: every
	// member reaches its set through addToSet, which journals it.
	d.addToSet(setSkippedCalls, "during")
	d.addToSet(setUsedCallIDs, "call-during")
	d.addToSet(setLossSeen, "during")
	d.losses = append(d.losses, ir.Loss{Path: "candidates[0].during"})
	d.bufferedCalls = append(d.bufferedCalls, bufferedCall{call: ir.ToolUseBlock{ID: "call-during"}})
	d.nextIndex++
	d.started = true

	d.restore(s)

	if !reflect.DeepEqual(d.skippedCalls, wantSkipped) || !reflect.DeepEqual(d.usedCallIDs, wantUsed) || !reflect.DeepEqual(d.lossSeen, wantSeen) {
		t.Fatalf("sets after restore = skipped %v used %v seen %v, want %v %v %v", d.skippedCalls, d.usedCallIDs, d.lossSeen, wantSkipped, wantUsed, wantSeen)
	}
	if !reflect.DeepEqual(d.losses, wantLosses) {
		t.Fatalf("losses after restore = %v, want %v", d.losses, wantLosses)
	}
	if !reflect.DeepEqual(d.bufferedCalls, wantBuffered) {
		t.Fatalf("bufferedCalls after restore = %v, want %v", d.bufferedCalls, wantBuffered)
	}
	if d.nextIndex != 0 || d.started {
		t.Fatalf("scalar state after restore = nextIndex %d started %v, want 0 false", d.nextIndex, d.started)
	}

	// After the rollback the decoder keeps working: a later chunk that adds
	// the same members and fails leaves nothing behind either.
	s2 := d.snapshot()
	d.addToSet(setSkippedCalls, "during")
	d.addToSet(setLossSeen, "later")
	d.restore(s2)
	if !reflect.DeepEqual(d.skippedCalls, wantSkipped) || !reflect.DeepEqual(d.lossSeen, wantSeen) {
		t.Fatalf("sets after second restore = skipped %v seen %v, want %v %v", d.skippedCalls, d.lossSeen, wantSkipped, wantSeen)
	}
	if len(d.setAdds) != 0 {
		t.Fatalf("journal length after restore = %d, want 0", len(d.setAdds))
	}
}

// TestGeminiStreamTransactionCopyOwnsSetJournal pins that a transaction copy
// does not share the storage behind the original's set journal. The original
// grows its journal to spare capacity, the copy is taken, and each then adds
// to its own set: with shared backing storage the copy's entry would land in
// the original's array, and the original's rollback would then delete a member
// of the original's set that the copy never added, or vice versa.
func TestGeminiStreamTransactionCopyOwnsSetJournal(t *testing.T) {
	d := NewStreamDecoder()
	// Give the original's journal spare capacity past its current length.
	for i := 0; i < 3; i++ {
		d.addToSet(setLossSeen, "history")
	}
	copied := d.transactionCopy()

	// The original snapshots, then adds; the copy adds to its own set.
	s := d.snapshot()
	d.addToSet(setLossSeen, "original-added")
	copied.addToSet(setLossSeen, "copy-added")

	d.restore(s)
	if _, ok := d.lossSeen["original-added"]; ok {
		t.Fatalf("original's addition survived its restore: %v", d.lossSeen)
	}
	if _, ok := d.lossSeen["copy-added"]; ok {
		t.Fatalf("original's set gained the copy's member: %v", d.lossSeen)
	}
	if _, ok := copied.lossSeen["copy-added"]; !ok {
		t.Fatalf("copy lost its own member when the original rolled back: %v", copied.lossSeen)
	}
	if _, ok := copied.lossSeen["original-added"]; ok {
		t.Fatalf("copy's set gained the original's member: %v", copied.lossSeen)
	}

	// Rolling the copy back removes its own addition and nothing else.
	before := copied.snapshot()
	copied.addToSet(setLossSeen, "copy-rolled-back")
	copied.restore(before)
	if _, ok := copied.lossSeen["copy-rolled-back"]; ok {
		t.Fatalf("copy's rolled-back member survived: %v", copied.lossSeen)
	}
	if !copied.lossSeen["copy-added"] || !d.lossSeen["history"] {
		t.Fatalf("members added before the snapshots were lost: copy %v original %v", copied.lossSeen, d.lossSeen)
	}
}
