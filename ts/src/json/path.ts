export type PathSegment = string | number;

const PATH_PART = /([^.[\]]+)|\[(\d+)\]/g;

/**
 * Splits a loss path into segments. A root key that itself contains dots or
 * brackets stays one segment, matching how the source was walked.
 */
export function parsePath(path: string): PathSegment[] {
  const segments: PathSegment[] = [];
  for (const match of path.matchAll(PATH_PART))
    segments.push(match[1] !== undefined ? match[1] : Number(match[2]));
  return segments;
}
