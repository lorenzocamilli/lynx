import useProjectTransitionMutation from "./useProjectTransitionMutation";

import { useOpenProjectMutation as _useOpenProjectMutation } from "lib/graphql/generated";

export default function useOpenProjectMutation() {
  return useProjectTransitionMutation(_useOpenProjectMutation({ errorPolicy: "all" }), (data) => !!data.openProject);
}
