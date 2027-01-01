use oxa_ir::Block;

fn running_ir() -> oxa_ir::Request {
    let mut req: oxa_ir::Request = serde_json::from_str(
        r#"{"model":"m","messages":[
         {"role":"user","content":[{"type":"text","text":"start"}]},
         {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":"{}"}]},
         {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"started"}],"status":"running"}]}
        ]}"#,
    )
    .unwrap();
    if let Block::ToolResult { status, .. } = &mut req.messages[2].content[0] {
        status.get_or_insert_with(|| "running".to_string());
    }
    req
}

#[test]
fn running_is_refused_on_all_five_non_anthropic_faces() {
    let req = running_ir();
    let expected = |face: &str| {
        format!(
            "{face}: async tool result \"running\" has no equivalent on the target face (spec/12 N-AN-24)"
        )
    };
    let cc = oxa_chatcompletions::encode_request(&req, &oxa_chatcompletions::Config::default())
        .expect_err("cc refusal");
    assert_eq!(cc.to_string(), expected("chatcompletions"));

    let resp = oxa_responses::encode_request(&req, &oxa_responses::Config::default())
        .expect_err("responses refusal");
    assert_eq!(resp.to_string(), expected("responses"));

    let gem = oxa_gemini::encode_request(&req, &oxa_gemini::Config::default())
        .expect_err("gemini refusal");
    assert_eq!(gem.to_string(), expected("gemini"));

    let inter = oxa_gemini::interactions::encode_request_json(&req, &oxa_gemini::Config::default())
        .expect_err("interactions refusal");
    assert_eq!(inter.to_string(), expected("interactions"));

    let jev = oxa_jev::encode_request(&req, &oxa_jev::Config::default()).expect_err("jev refusal");
    assert_eq!(jev.to_string(), expected("jev"));
}
