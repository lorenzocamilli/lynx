import { Reference, useApolloClient } from "@apollo/client";
import CancelIcon from "@mui/icons-material/Cancel";
import { Alert, Box, Button, CircularProgress, Link, MenuItem, Paper, Snackbar, Typography } from "@mui/material";
import { useRouter } from "next/router";
import { useState } from "react";

import dropInterceptedRequests from "../dropInterceptedRequests";

import { useInterceptedRequests } from "lib/InterceptedRequestsContext";
import RequestsTable from "lib/components/RequestsTable";
import useContextMenu from "lib/components/useContextMenu";
import {
  GetInterceptedRequestDocument,
  GetInterceptedRequestQuery,
  GetInterceptedRequestQueryVariables,
  HttpProtocol,
  useCancelRequestMutation,
  useCancelResponseMutation,
  useCreateSenderRequestFromInterceptedRequestMutation,
  useModifyRequestMutation,
} from "lib/graphql/generated";

function Requests(): JSX.Element {
  const interceptedRequests = useInterceptedRequests();
  const router = useRouter();
  const activeId = router.query.id as string | undefined;
  const client = useApolloClient();

  const [modifyRequest] = useModifyRequestMutation();

  const [copyError, setCopyError] = useState("");
  const [createSenderReqFromIntercept, { loading: copying }] = useCreateSenderRequestFromInterceptedRequestMutation({
    onCompleted({ createSenderRequestFromInterceptedRequest }) {
      setNewSenderReqId(createSenderRequestFromInterceptedRequest.id);
      setCopiedNotifOpen(true);
    },
  });

  const [cancelRequest] = useCancelRequestMutation();
  const [cancelResponse] = useCancelResponseMutation();
  const [dropping, setDropping] = useState(false);
  const [dropError, setDropError] = useState("");

  const handleDropAll = async () => {
    if (dropping || !interceptedRequests?.length) return;
    setDropping(true);
    setDropError("");
    try {
      await dropInterceptedRequests(
        [...interceptedRequests],
        async (id) => (await cancelRequest({ variables: { id } })).data?.cancelRequest.success === true,
        async (requestID) => (await cancelResponse({ variables: { requestID } })).data?.cancelResponse.success === true,
        (id) => {
          client.cache.modify({
            fields: {
              interceptedRequests(existing: readonly Reference[] = [], { readField }) {
                return existing.filter((ref) => id !== readField("id", ref));
              },
            },
          });
        }
      );
      await router.replace("/proxy/intercept");
    } catch (error) {
      setDropError(error instanceof Error ? error.message : "Unable to drop intercepted items.");
    } finally {
      setDropping(false);
    }
  };

  const [copyToSenderId, setCopyToSenderId] = useState("");
  const [newSenderReqId, setNewSenderReqId] = useState("");
  const [copiedNotifOpen, setCopiedNotifOpen] = useState(false);
  const [Menu, handleContextMenu, handleContextMenuClose] = useContextMenu();

  const handleRowClick = (id: string) => {
    router.push(`/proxy/intercept?id=${id}`);
  };

  const handleRowContextClick = (e: React.MouseEvent, id: string) => {
    setCopyToSenderId(id);
    handleContextMenu(e);
  };

  const handleCopyToSenderClick = async () => {
    handleContextMenuClose();
    if (copying) return;
    setCopyError("");
    try {
      await createSenderReqFromIntercept({ variables: { id: copyToSenderId } });
    } catch (error) {
      setCopyError(error instanceof Error ? error.message : "Unable to copy intercepted request to Sender.");
    }
  };

  const handleInterceptResponseClick = async () => {
    handleContextMenuClose();
    const targetId = copyToSenderId;
    const { data } = await client.query<GetInterceptedRequestQuery, GetInterceptedRequestQueryVariables>({
      query: GetInterceptedRequestDocument,
      variables: { id: targetId },
      fetchPolicy: "network-only",
    });
    const r = data?.interceptedRequest;
    if (!r) return;
    modifyRequest({
      variables: {
        request: {
          id: r.id,
          url: r.url,
          method: r.method,
          proto: r.proto ?? HttpProtocol.Http20,
          headers: r.headers?.filter((h) => h.key !== "") || [],
          body: r.body || undefined,
          modifyResponse: true,
        },
      },
      update(cache) {
        cache.modify({
          fields: {
            interceptedRequests(existing: readonly Reference[], { readField }) {
              return existing.filter((ref) => targetId !== readField("id", ref));
            },
          },
        });
      },
      onCompleted() {
        router.push(`/proxy/intercept?id=${targetId}`);
      },
    });
  };

  const handleCloseCopiedNotif = (_: Event | React.SyntheticEvent, reason?: string) => {
    if (reason === "clickaway") return;
    setCopiedNotifOpen(false);
  };

  return (
    <Box>
      {dropError && (
        <Alert severity="error" onClose={() => setDropError("")} sx={{ m: 1 }}>
          Drop all did not complete. Some items may already have been dropped. {dropError}
        </Alert>
      )}
      {copyError && (
        <Alert severity="error" onClose={() => setCopyError("")} sx={{ m: 1 }}>
          {copyError}
        </Alert>
      )}
      <Menu>
        <MenuItem onClick={handleInterceptResponseClick}>Intercept response</MenuItem>
        <MenuItem onClick={handleCopyToSenderClick} disabled={copying}>
          Copy request to Sender
        </MenuItem>
      </Menu>
      <Snackbar
        open={copiedNotifOpen}
        autoHideDuration={3000}
        onClose={handleCloseCopiedNotif}
        anchorOrigin={{ horizontal: "center", vertical: "bottom" }}
      >
        <Alert onClose={handleCloseCopiedNotif} severity="info">
          Request was copied. <Link href={`/sender?id=${newSenderReqId}`}>Edit in Sender.</Link>
        </Alert>
      </Snackbar>
      {interceptedRequests && interceptedRequests.length > 0 && (
        <Box sx={{ p: 1 }}>
          <Button
            size="small"
            variant="outlined"
            color="error"
            startIcon={dropping ? <CircularProgress size={16} /> : <CancelIcon />}
            onClick={handleDropAll}
            disabled={dropping}
          >
            Drop all
          </Button>
        </Box>
      )}
      {interceptedRequests && interceptedRequests.length > 0 && (
        <RequestsTable
          requests={interceptedRequests}
          onRowClick={handleRowClick}
          onContextMenu={handleRowContextClick}
          activeRowId={activeId}
          oldestFirst
        />
      )}
      <Box sx={{ mt: 2, height: "100%" }}>
        {interceptedRequests?.length === 0 && (
          <Paper variant="centered">
            <Typography>No pending intercepted requests.</Typography>
          </Paper>
        )}
      </Box>
    </Box>
  );
}

export default Requests;
