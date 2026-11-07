import type { KeyValuePair } from "./components/KeyValuePair";

function updateURLQueryParams(url: string, queryParams: KeyValuePair[]) {
  // Split text rather than constructing URL: request editors accept malformed
  // and relative targets. A fragment's '?' never starts the query.
  const fragmentIndex = url.indexOf("#");
  const fragment = fragmentIndex === -1 ? "" : url.slice(fragmentIndex);
  const target = fragmentIndex === -1 ? url : url.slice(0, fragmentIndex);
  const questionMarkIndex = target.indexOf("?");
  const base = questionMarkIndex === -1 ? target : target.slice(0, questionMarkIndex);

  const searchParams = new URLSearchParams();
  for (const { key, value } of queryParams.filter(({ key }) => key !== "")) {
    searchParams.append(key, value);
  }

  // Values are decoded editor text; keep the serializer's escaping intact.
  const query = searchParams.toString();
  return base + (query === "" ? "" : "?" + query) + fragment;
}

export default updateURLQueryParams;
