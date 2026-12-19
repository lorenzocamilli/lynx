import assert from "node:assert/strict";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { pathToFileURL } from "node:url";

import ts from "typescript";

const output = await mkdtemp(join(tmpdir(), "lynx-drop-tests-"));
after(() => rm(output, { recursive: true, force: true }));
const source = await readFile(new URL("../src/features/intercept/dropInterceptedRequests.ts", import.meta.url), "utf8");
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ES2022, target: ts.ScriptTarget.ES2022 },
});
const destination = join(output, "dropInterceptedRequests.mjs");
await writeFile(destination, outputText);
const { default: dropInterceptedRequests } = await import(pathToFileURL(destination).href);

const pending = [{ id: "request", response: null }, { id: "response", response: {} }, { id: "later" }];

test("mixed pending items use the matching phase and remove only confirmed successes", async () => {
  const actions = [];
  await dropInterceptedRequests(
    pending,
    async (id) => {
      actions.push(["request", id]);
      return true;
    },
    async (id) => {
      actions.push(["response", id]);
      return true;
    },
    (id) => actions.push(["removed", id])
  );
  assert.deepEqual(actions, [
    ["request", "request"],
    ["removed", "request"],
    ["response", "response"],
    ["removed", "response"],
    ["request", "later"],
    ["removed", "later"],
  ]);
});

for (const failure of ["rejection", "unsuccessful result"]) {
  test(`${failure} stops the batch without removing failed or unattempted items`, async () => {
    const removed = [];
    const attempted = [];
    await assert.rejects(
      dropInterceptedRequests(
        pending,
        async (id) => {
          attempted.push(id);
          return true;
        },
        async (id) => {
          attempted.push(id);
          if (failure === "rejection") throw new Error("network failure");
          return false;
        },
        (id) => removed.push(id)
      ),
      failure === "rejection" ? /network failure/ : /Could not drop intercepted item response/
    );
    assert.deepEqual(attempted, ["request", "response"]);
    assert.deepEqual(removed, ["request"]);
  });
}

test("an empty queue performs no mutations", async () => {
  const unexpected = () => assert.fail("unexpected action");
  await dropInterceptedRequests([], unexpected, unexpected, unexpected);
});
