import assert from "node:assert/strict";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { pathToFileURL } from "node:url";

import ts from "typescript";

// Compile the real, pure helpers without loading React or adding a test runtime.
// Full type checking remains a separate `npm run typecheck` gate.
const output = await mkdtemp(join(tmpdir(), "lynx-url-tests-"));
after(() => rm(output, { recursive: true, force: true }));

async function loadHelper(name) {
  const source = await readFile(new URL(`../src/lib/${name}`, import.meta.url), "utf8");
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.ES2022, target: ts.ScriptTarget.ES2022 },
    fileName: name,
  });
  const destination = join(output, `${name}.mjs`);
  await writeFile(destination, outputText);
  return import(pathToFileURL(destination).href);
}

const { queryParamsFromURL } = await loadHelper("queryParamsFromURL.tsx");
const { default: updateURLQueryParams } = await loadHelper("updateURLQueryParams.ts");

const cases = [
  {
    name: "serialization does not decode escaped punctuation or percent text",
    url: "/raw%2Fpath?slash=%2F&percent=%252F&hash=%23&amp=%26#raw%23fragment",
    pairs: [
      { key: "slash", value: "/" },
      { key: "percent", value: "%2F" },
      { key: "hash", value: "#" },
      { key: "amp", value: "&" },
    ],
    edited: "/raw%2Fpath?slash=%2F&percent=%252F&hash=%23&amp=%26#raw%23fragment",
  },
  {
    name: "encoded delimiters and literal percent escapes",
    url: "https://example.test/path?a=%26%23%3D%3F%2F&b=%2526#fragment?untouched",
    pairs: [
      { key: "a", value: "&#=?/" },
      { key: "b", value: "%26" },
    ],
    edited: "https://example.test/path?a=%26%23%3D%3F%2F&b=%2526#fragment?untouched",
  },
  {
    name: "repeated keys, empty values, bare keys and plus/space encoding",
    url: "/path?a=one&a=&bare&plus=%2B&space=hello+world#",
    pairs: [
      { key: "a", value: "one" },
      { key: "a", value: "" },
      { key: "bare", value: "" },
      { key: "plus", value: "+" },
      { key: "space", value: "hello world" },
    ],
    edited: "/path?a=one&a=&bare=&plus=%2B&space=hello+world#",
  },
  {
    name: "Unicode keys and values",
    url: "not a valid host/path?%E9%9B%AA=caf%C3%A9#片?x=y",
    pairs: [{ key: "雪", value: "café" }],
    edited: "not a valid host/path?%E9%9B%AA=caf%C3%A9#片?x=y",
  },
  {
    name: "malformed percent and UTF-8 escapes use forgiving form decoding",
    url: "http://[broken/?x=%ZZ&y=%FF#raw%fragment",
    pairs: [
      { key: "x", value: "%ZZ" },
      { key: "y", value: "\uFFFD" },
    ],
    edited: "http://[broken/?x=%25ZZ&y=%EF%BF%BD#raw%fragment",
  },
];

for (const { name, url, pairs, edited } of cases) {
  test(name, () => {
    assert.deepEqual(queryParamsFromURL(url), pairs);
    assert.equal(updateURLQueryParams(url, pairs), edited);
    assert.deepEqual(queryParamsFromURL(edited), pairs);
    assert.equal(updateURLQueryParams(edited, queryParamsFromURL(edited)), edited);
  });
}

test("a question mark in a fragment does not start a query", () => {
  const url = "https://example.test/path#fragment?not=a-query";
  assert.deepEqual(queryParamsFromURL(url), []);
  assert.equal(
    updateURLQueryParams(url, [{ key: "new", value: "&#" }]),
    "https://example.test/path?new=%26%23#fragment?not=a-query"
  );
});

test("removing all rows preserves the path and entire fragment", () => {
  assert.equal(updateURLQueryParams("/path?old=value#fragment#again?x=y", []), "/path#fragment#again?x=y");
  assert.equal(updateURLQueryParams("/path?#", []), "/path#");
});

test("empty editor placeholder rows do not add query parameters", () => {
  assert.equal(updateURLQueryParams("/path#fragment", [{ key: "", value: "" }]), "/path#fragment");
  assert.equal(
    updateURLQueryParams("/path", [
      { key: "", value: "ignored" },
      { key: "a&b", value: "c#d" },
    ]),
    "/path?a%26b=c%23d"
  );
});

test("empty and relative URLs do not require a valid absolute URL", () => {
  for (const url of ["", "relative/path", "http://[invalid", "#fragment?x=y"]) {
    assert.deepEqual(queryParamsFromURL(url), []);
    assert.equal(updateURLQueryParams(url, []), url);
  }
});
