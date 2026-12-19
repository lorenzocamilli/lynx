import type { ApolloClient, FetchResult, NormalizedCacheObject } from "@apollo/client";

// A full reset cancels old in-flight queries, removes inactive/detail/page caches,
// and refetches active observers. Field-by-field invalidation misses new features.
export default async function completeProjectTransition<T>(
  client: Pick<ApolloClient<NormalizedCacheObject>, "resetStore">,
  result: FetchResult<T>,
  succeeded: (data: T) => boolean
): Promise<void> {
  if (result.errors?.length || !result.data || !succeeded(result.data)) return;
  try {
    await client.resetStore();
  } catch (error) {
    throw new Error("Project changed, but refreshing project data failed. Reload the page before continuing.", {
      cause: error,
    });
  }
}
