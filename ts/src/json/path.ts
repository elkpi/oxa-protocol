export type PathSegment = string | number;

const PATH_PART = /([^.[\]]+)|\[(\d+)\]/g;

/** Splits a structural loss path into key and array-index segments. */
export function parsePath(path: string): PathSegment[] {
  const segments: PathSegment[] = [];
  for (const match of path.matchAll(PATH_PART))
    segments.push(match[1] !== undefined ? match[1] : Number(match[2]));
  return segments;
}
