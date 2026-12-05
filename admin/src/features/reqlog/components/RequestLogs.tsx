import { Alert, Box, Button, Link, MenuItem, Snackbar } from "@mui/material";
import { useRouter } from "next/router";
import { useState } from "react";

import Actions from "./Actions";
import LogDetail from "./LogDetail";
import Search from "./Search";

import RequestsTable from "lib/components/RequestsTable";
import SplitPane from "lib/components/SplitPane";
import useContextMenu from "lib/components/useContextMenu";
import { curlFromRequest } from "lib/curlFromRequest";
import {
  useCreateSenderRequestFromHttpRequestLogMutation,
  useDeleteHttpRequestLogMutation,
  useHttpRequestLogLazyQuery,
  useHttpRequestLogsCountQuery,
  useHttpRequestLogsQuery,
} from "lib/graphql/generated";
import { useSSE } from "lib/useSSE";

const PAGE_SIZE = 50;

export function RequestLogs(): JSX.Element {
  const router = useRouter();
  const id = router.query.id as string | undefined;
  const [pageOffsets, setPageOffsets] = useState([0]);
  const offset = pageOffsets[pageOffsets.length - 1];
  const [actionError, setActionError] = useState("");

  const { data, previousData, loading, error, refetch } = useHttpRequestLogsQuery({
    variables: { limit: PAGE_SIZE, offset },
    fetchPolicy: "network-only",
  });

  const { data: countData, refetch: refetchCount } = useHttpRequestLogsCountQuery({
    fetchPolicy: "network-only",
  });

  useSSE((type) => {
    if (type === "request_log" || type === "response_log") {
      refetch();
      refetchCount();
    }
  }, 300);

  const requests = (data ?? previousData)?.httpRequestLogs ?? [];
  const totalCount = countData?.httpRequestLogsCount ?? 0;
  const showLoadMore = requests.length > 0;

  const [deleteHttpRequestLog] = useDeleteHttpRequestLogMutation();
  const [createSenderReqFromLog] = useCreateSenderRequestFromHttpRequestLogMutation({
    onCompleted({ createSenderRequestFromHttpRequestLog }) {
      setNewSenderReqId(createSenderRequestFromHttpRequestLog.id);
      setCopiedReqNotifOpen(true);
    },
  });

  const [copyToSenderId, setCopyToSenderId] = useState("");
  const [Menu, handleContextMenu, handleContextMenuClose] = useContextMenu();
  const [getFullLog] = useHttpRequestLogLazyQuery();

  const handleCopyToSenderClick = async () => {
    handleContextMenuClose();
    setActionError("");
    try {
      await createSenderReqFromLog({ variables: { id: copyToSenderId } });
    } catch (error) {
      setActionError(error instanceof Error ? error.message : "Could not copy request to Sender.");
    }
  };

  const [curlCopiedOpen, setCurlCopiedOpen] = useState(false);
  const handleCopyAsCurlClick = async () => {
    handleContextMenuClose();
    setActionError("");
    try {
      const { data } = await getFullLog({ variables: { id: copyToSenderId } });
      const log = data?.httpRequestLog;
      if (!log) return;
      if (log.bodyTruncated) {
        setActionError("Cannot export a truncated request capture. Recapture the complete body first.");
        return;
      }
      await navigator.clipboard.writeText(curlFromRequest(log.method, log.url, log.headers, log.body));
      setCurlCopiedOpen(true);
    } catch (error) {
      setActionError(error instanceof Error ? error.message : "Could not export request.");
    }
  };

  const handleDeleteClick = async () => {
    handleContextMenuClose();
    await deleteHttpRequestLog({ variables: { id: copyToSenderId } });
    if (id === copyToSenderId) {
      router.replace("/proxy/logs");
    }
    refetch();
    refetchCount();
  };

  const [newSenderReqId, setNewSenderReqId] = useState("");
  const [copiedReqNotifOpen, setCopiedReqNotifOpen] = useState(false);
  const handleCloseCopiedNotif = (_: Event | React.SyntheticEvent, reason?: string) => {
    if (reason === "clickaway") return;
    setCopiedReqNotifOpen(false);
  };

  const handleRowClick = (rowId: string) => {
    router.push(`/proxy/logs?id=${rowId}`);
  };

  const handleRowContextClick = (e: React.MouseEvent, rowId: string) => {
    setCopyToSenderId(rowId);
    handleContextMenu(e);
  };

  return (
    <Box display="flex" flexDirection="column" height="100%">
      {actionError && (
        <Alert severity="error" onClose={() => setActionError("")}>
          {actionError}
        </Alert>
      )}
      {error && <Alert severity="error">{error.message}</Alert>}
      <Box display="flex">
        <Box flex="1 auto">
          <Search
            onFilterChange={() => {
              setPageOffsets([0]);
              refetch({ limit: PAGE_SIZE, offset: 0 });
            }}
          />
        </Box>
        <Box pt={0.5}>
          <Actions />
        </Box>
      </Box>
      <Box sx={{ display: "flex", flex: "1 auto", position: "relative" }}>
        <SplitPane split="horizontal" size={"40%"}>
          <Box sx={{ width: "100%", height: "100%", pb: 2 }}>
            <Box sx={{ width: "100%", height: "100%", overflow: "scroll" }}>
              <Menu>
                <MenuItem onClick={handleCopyAsCurlClick}>Copy as cURL</MenuItem>
                <MenuItem onClick={handleCopyToSenderClick}>Copy request to Sender</MenuItem>
                <MenuItem onClick={handleDeleteClick}>Delete request</MenuItem>
              </Menu>
              <Snackbar
                open={copiedReqNotifOpen}
                autoHideDuration={3000}
                onClose={handleCloseCopiedNotif}
                anchorOrigin={{ horizontal: "center", vertical: "bottom" }}
              >
                <Alert onClose={handleCloseCopiedNotif} severity="info">
                  Request was copied. <Link href={`/sender?id=${newSenderReqId}`}>Edit in Sender.</Link>
                </Alert>
              </Snackbar>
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
              <RequestsTable
                requests={requests}
                activeRowId={id}
                onRowClick={handleRowClick}
                onContextMenu={handleRowContextClick}
                rowNumberBase={totalCount ? totalCount - offset : requests.length}
              />
              {(showLoadMore || offset > 0) && (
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
                    disabled={loading || !showLoadMore}
                    onClick={() => setPageOffsets((pages) => [...pages, offset + requests.length])}
                  >
                    Older
                  </Button>
                </Box>
              )}
            </Box>
          </Box>
          <LogDetail id={id} />
        </SplitPane>
      </Box>
    </Box>
  );
}
