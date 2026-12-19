import { ApolloError, MutationTuple, OperationVariables } from "@apollo/client";
import { useState } from "react";

import completeProjectTransition from "../completeProjectTransition";

// Keep the action busy until the new project's active queries have loaded, and
// expose refresh failures through the same error result the project UI displays.
export default function useProjectTransitionMutation<T, V extends OperationVariables>(
  [mutate, result]: MutationTuple<T, V>,
  succeeded: (data: T) => boolean
): MutationTuple<T, V> {
  const [busy, setBusy] = useState(false);
  const [transitionError, setTransitionError] = useState<ApolloError>();
  const transition: typeof mutate = async (options) => {
    setBusy(true);
    setTransitionError(undefined);
    try {
      const response = await mutate(options);
      await completeProjectTransition(result.client, response, succeeded);
      return response;
    } catch (error) {
      setTransitionError(error instanceof ApolloError ? error : new ApolloError({ errorMessage: String(error) }));
      // Project callers display result.error; event handlers must not leave a
      // rejected mutation/refresh promise unhandled.
      return {};
    } finally {
      setBusy(false);
    }
  };
  return [
    transition,
    {
      ...result,
      loading: result.loading || busy,
      error: transitionError || result.error,
      reset() {
        setTransitionError(undefined);
        result.reset();
      },
    },
  ];
}
