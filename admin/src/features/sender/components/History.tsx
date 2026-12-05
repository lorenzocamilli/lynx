import { Alert, Box, Button, MenuItem, Paper, Snackbar, Typography } from "@mui/material";
import { useRouter } from "next/router";
import { useState } from "react";

const PAGE_SIZE = 50;

import RequestsTable from "lib/components/RequestsTable";
import useContextMenu from "lib/components/useContextMenu";
import { curlFromRequest } from "lib/curlFromRequest";
import {
  useDeleteSenderRequestMutation,
  useGetSenderRequestLazyQuery,
  useGetSenderRequestsQuery,
} from "lib/graphql/generated";

function History(): JSX.Element {
  const [pageOffsets, setPageOffsets] = useState([0]);
  const offset = pageOffsets[pageOffsets.length - 1];
  const { data, loading, error, refetch } = useGetSenderRequestsQuery({
    variables: { limit: PAGE_SIZE, offset },
    fetchPolicy: "cache-and-network",
  });

  const router = useRouter();
  const activeId = router.query.id as string | undefined;

  const [contextId, setContextId] = useState("");
  const [Menu, handleContextMenu, handleContextMenuClose] = useContextMenu();
  const [deleteSenderRequest] = useDeleteSenderRequestMutation();
  const [getFullRequest] = useGetSenderRequestLazyQuery();
  const [curlCopiedOpen, setCurlCopiedOpen] = useState(false);

  const handleRowClick = (id: string) => {
    router.push(`/sender?id=${id}`);
  };

  const handleRowContextMenu = (e: React.MouseEvent, id: string) => {
    setContextId(id);
    handleContextMenu(e);
  };

  const handleCopyAsCurlClick = async () => {
    handleContextMenuClose();
    const { data } = await getFullRequest({ variables: { id: contextId } });
    const req = data?.senderRequest;
    if (!req) return;
    await navigator.clipboard.writeText(curlFromRequest(req.method, req.url, req.headers ?? [], req.body));
    setCurlCopiedOpen(true);
  };

  const handleDeleteClick = async () => {
    handleContextMenuClose();
    await deleteSenderRequest({ variables: { id: contextId } });
    if (activeId === contextId) {
      router.replace("/sender");
    }
    refetch();
  };

  return (
    <Box>
      {error && <Alert severity="error">{error.message}</Alert>}
      <Menu>
        <MenuItem onClick={handleCopyAsCurlClick}>Copy as cURL</MenuItem>
        <MenuItem onClick={handleDeleteClick}>Delete request</MenuItem>
      </Menu>
      <Snackbar
        open={curlCopiedOpen}
        autoHideDuration={3000}
        onClose={() => setCurlCopiedOpen(false)}
        anchorOrigin={{ horizontal: "center", vertical: "bottom" }}
      >
        <Alert onClose={() => setCurlCopiedOpen(false)} severity="success">
          cURL command copied to clipboard.
        </Alert>
      </Snackbar>
      {data?.senderRequests && data?.senderRequests.length > 0 && (
        <>
          <RequestsTable
            requests={data.senderRequests}
            onRowClick={handleRowClick}
            onContextMenu={handleRowContextMenu}
            activeRowId={activeId}
          />
        </>
      )}
      <Box sx={{ display: "flex", justifyContent: "center", py: 1 }}>
        <Button
          size="small"
          disabled={loading || offset === 0}
          onClick={() => setPageOffsets((pages) => pages.slice(0, -1))}
        >
          Newer
        </Button>
        <Button
          size="small"
          disabled={loading || !data?.senderRequests.length}
          onClick={() => setPageOffsets((pages) => [...pages, offset + (data?.senderRequests.length ?? 0)])}
        >
          Older
        </Button>
      </Box>
      <Box sx={{ mt: 2, height: "100%" }}>
        {!loading && data?.senderRequests.length === 0 && (
          <Paper variant="centered">
            <Typography>No requests created yet.</Typography>
          </Paper>
        )}
      </Box>
    </Box>
  );
}

export default History;
