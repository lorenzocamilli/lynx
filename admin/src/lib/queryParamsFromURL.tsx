import type { KeyValuePair } from "./components/KeyValuePair";

export function queryParamsFromURL(url: string): KeyValuePair[] {
  const fragmentIndex = url.indexOf("#");
  const target = fragmentIndex === -1 ? url : url.slice(0, fragmentIndex);
  const questionMarkIndex = target.indexOf("?");
  if (questionMarkIndex === -1) {
    return [];
  }

  const queryParams: KeyValuePair[] = [];

  // Form-style decoding is intentionally forgiving of malformed escapes.
  const searchParams = new URLSearchParams(target.slice(questionMarkIndex + 1));
  for (const [key, value] of searchParams) {
    queryParams.push({ key, value });
  }

  return queryParams;
}
