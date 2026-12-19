import assert from "node:assert/strict";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { pathToFileURL } from "node:url";

import apollo from "@apollo/client/core/core.cjs";
import ts from "typescript";

const { ApolloClient, ApolloLink, InMemoryCache, Observable, gql } = apollo;
const output = await mkdtemp(join(tmpdir(), "lynx-project-tests-"));
after(() => rm(output, { recursive: true, force: true }));
const source = await readFile(
  new URL("../src/features/projects/completeProjectTransition.ts", import.meta.url),
  "utf8"
);
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ES2022, target: ts.ScriptTarget.ES2022 },
});
const destination = join(output, "completeProjectTransition.mjs");
await writeFile(destination, outputText);
const { default: completeProjectTransition } = await import(pathToFileURL(destination).href);

const activeQuery = gql(
  await readFile(new URL("../src/features/projects/graphql/activeProject.graphql", import.meta.url), "utf8")
);
const openMutation = gql(
  await readFile(new URL("../src/features/projects/graphql/openProject.graphql", import.meta.url), "utf8")
);
const closeMutation = gql(
  await readFile(new URL("../src/features/projects/graphql/closeProject.graphql", import.meta.url), "utf8")
);
const snapshotQuery = gql`
  query Snapshot($offset: Int!) {
    projects {
      id
      name
      isActive
    }
    httpRequestLogs(offset: $offset) {
      id
      body
    }
    httpRequestLogsCount
    httpRequestLogFilter {
      onlyInScope
      searchExpression
    }
    senderRequests(offset: $offset) {
      id
      body
      response {
        id
        statusCode
      }
    }
    scope {
      url
    }
  }
`;
const detailQuery = gql`
  query Detail($id: ID!) {
    senderRequest(id: $id) {
      id
      body
    }
  }
`;

function project(id, active) {
  return {
    __typename: "Project",
    id,
    name: id,
    isActive: id === active,
    settings: {
      __typename: "ProjectSettings",
      intercept: {
        __typename: "InterceptSettings",
        requestsEnabled: id === "A",
        responsesEnabled: id === "B",
        requestFilter: id,
        responseFilter: null,
      },
    },
  };
}

function fixture() {
  let active = "A";
  const requests = [];
  const client = new ApolloClient({
    cache: new InMemoryCache({ typePolicies: { ProjectSettings: { merge: true } } }),
    link: new ApolloLink(
      (operation) =>
        new Observable((observer) => {
          requests.push(operation.operationName);
          let data;
          switch (operation.operationName) {
            case "OpenProject":
              active = operation.variables.id;
              data = { openProject: project(active, active) };
              break;
            case "CloseProject":
              active = null;
              data = { closeProject: { __typename: "CloseProjectResult", success: true } };
              break;
            case "ActiveProject":
              data = { activeProject: active ? project(active, active) : null };
              break;
            case "Detail":
              data = {
                senderRequest: { __typename: "SenderRequest", id: operation.variables.id, body: `${active} detail` },
              };
              break;
            case "Snapshot":
              data = {
                projects: [project("A", active), project("B", active)],
                httpRequestLogs: active
                  ? [{ __typename: "HttpRequestLog", id: `${active}-log`, body: `${active} log` }]
                  : [],
                httpRequestLogsCount: active === "A" ? 5 : active === "B" ? 9 : 0,
                httpRequestLogFilter: active
                  ? { __typename: "HttpRequestLogFilter", onlyInScope: active === "A", searchExpression: active }
                  : null,
                senderRequests: active
                  ? [
                      {
                        __typename: "SenderRequest",
                        id: `${active}-sender`,
                        body: `${active} sender`,
                        response: {
                          __typename: "HttpResponseLog",
                          id: `${active}-response`,
                          statusCode: active === "A" ? 201 : 404,
                        },
                      },
                    ]
                  : [],
                scope: active ? [{ __typename: "ScopeRule", url: `${active}.test` }] : [],
              };
              break;
            default:
              throw new Error(`Unexpected operation ${operation.operationName}`);
          }
          observer.next({ data });
          observer.complete();
        })
    ),
  });
  return { client, requests };
}

test("opening populated projects refreshes active data and removes inactive detail/page caches", async () => {
  const { client, requests } = fixture();
  const active = client.watchQuery({ query: activeQuery });
  const snapshot = client.watchQuery({ query: snapshotQuery, variables: { offset: 0 } });
  const subscriptions = [];
  const ready = [active, snapshot].map(
    (query) =>
      new Promise((resolve, reject) => {
        subscriptions.push(
          query.subscribe({
            next(result) {
              if (!result.loading) resolve(result);
            },
            error: reject,
          })
        );
      })
  );
  try {
    await Promise.all(ready);
    await client.query({ query: detailQuery, variables: { id: "old-detail" } });
    await client.query({ query: snapshotQuery, variables: { offset: 50 } });
    for (const id of ["B", "A"]) {
      const response = await client.mutate({ mutation: openMutation, variables: { id } });
      await completeProjectTransition(client, response, (data) => !!data.openProject);
      const selected = client.readQuery({ query: activeQuery }).activeProject;
      assert.equal(selected.id, id);
      assert.equal(selected.settings.intercept.requestsEnabled, id === "A");
      assert.equal(selected.settings.intercept.responsesEnabled, id === "B");
      const data = client.readQuery({ query: snapshotQuery, variables: { offset: 0 } });
      assert.equal(data.senderRequests[0].body, `${id} sender`);
      assert.equal(data.senderRequests[0].response.statusCode, id === "A" ? 201 : 404);
      assert.equal(data.httpRequestLogs[0].body, `${id} log`);
      assert.equal(data.httpRequestLogsCount, id === "A" ? 5 : 9);
      assert.equal(data.httpRequestLogFilter.searchExpression, id);
      assert.equal(data.scope[0].url, `${id}.test`);
      assert.deepEqual(
        data.projects.map((p) => p.isActive),
        [id === "A", id === "B"]
      );
      assert.equal(client.readQuery({ query: detailQuery, variables: { id: "old-detail" } }), null);
      assert.equal(client.readQuery({ query: snapshotQuery, variables: { offset: 50 } }), null);
    }
    assert.equal(requests.filter((name) => name === "ActiveProject").length, 3);
  } finally {
    subscriptions.forEach((s) => s.unsubscribe());
    client.stop();
  }
});

test("closing clears project data and refreshes the active project and list", async () => {
  const { client } = fixture();
  const active = client.watchQuery({ query: activeQuery });
  const snapshot = client.watchQuery({ query: snapshotQuery, variables: { offset: 0 } });
  const subscriptions = [];
  const ready = [active, snapshot].map(
    (query) =>
      new Promise((resolve, reject) => {
        subscriptions.push(
          query.subscribe({
            next(result) {
              if (!result.loading) resolve(result);
            },
            error: reject,
          })
        );
      })
  );
  try {
    await Promise.all(ready);
    const response = await client.mutate({ mutation: closeMutation });
    await completeProjectTransition(client, response, (data) => data.closeProject.success);
    assert.equal(client.readQuery({ query: activeQuery }).activeProject, null);
    const data = client.readQuery({ query: snapshotQuery, variables: { offset: 0 } });
    assert.deepEqual(data.senderRequests, []);
    assert.deepEqual(data.httpRequestLogs, []);
    assert.equal(data.httpRequestLogsCount, 0);
    assert.equal(data.httpRequestLogFilter, null);
    assert.deepEqual(data.scope, []);
    assert.deepEqual(
      data.projects.map((p) => p.isActive),
      [false, false]
    );
  } finally {
    subscriptions.forEach((s) => s.unsubscribe());
    client.stop();
  }
});

test("failed, partial-error and empty mutation results do not reset the cache", async () => {
  const client = { resetStore: () => assert.fail("unexpected cache reset") };
  for (const response of [
    {},
    { data: null },
    { data: { success: false } },
    { data: { success: true }, errors: [{ message: "failure" }] },
  ]) {
    await completeProjectTransition(client, response, (data) => data.success);
  }
});

test("transition completion waits for refetch and reports refresh failures", async () => {
  let release;
  const refetch = new Promise((resolve) => {
    release = resolve;
  });
  let completed = false;
  const transition = completeProjectTransition(
    { resetStore: () => refetch },
    { data: { success: true } },
    (data) => data.success
  ).then(() => {
    completed = true;
  });
  await Promise.resolve();
  assert.equal(completed, false);
  release();
  await transition;
  assert.equal(completed, true);
  const failure = new Error("offline");
  await assert.rejects(
    completeProjectTransition(
      {
        resetStore: async () => {
          throw failure;
        },
      },
      { data: { success: true } },
      (data) => data.success
    ),
    (error) => error.cause === failure && /Project changed.*Reload the page/.test(error.message)
  );
});
