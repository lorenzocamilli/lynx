import useProjectTransitionMutation from "./useProjectTransitionMutation";

import { useCloseProjectMutation as _useCloseProjectMutation } from "lib/graphql/generated";

export default function useCloseProjectMutation() {
  return useProjectTransitionMutation(
    _useCloseProjectMutation({ errorPolicy: "all" }),
    (data) => data.closeProject.success
  );
}
