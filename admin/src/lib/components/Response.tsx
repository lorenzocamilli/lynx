import { Alert, Box, Typography } from "@mui/material";

import ResponseTabs from "./ResponseTabs";

import ResponseStatus from "lib/components/ResponseStatus";
import { HttpResponseLog } from "lib/graphql/generated";

interface ResponseProps {
  response?: HttpResponseLog | null;
}

function Response({ response }: ResponseProps): JSX.Element {
  return (
    <Box height="100%" sx={{ display: "flex", flexDirection: "column" }}>
      {response?.bodyTruncated && (
        <Alert severity="warning" sx={{ flexShrink: 0 }}>
          Response capture is truncated. Size describes the stored prefix, not total traffic.
        </Alert>
      )}
      <Box sx={{ position: "relative", flex: "1 auto", minHeight: 0 }}>
        <Box sx={{ position: "absolute", right: 0, mt: 1.4 }}>
          <Typography variant="overline" color="textSecondary" sx={{ float: "right", ml: 3 }}>
            Response
          </Typography>
          {response && (
            <Box sx={{ float: "right", mt: 0.2 }}>
              <ResponseStatus
                proto={response.proto}
                statusCode={response.statusCode}
                statusReason={response.statusReason}
              />
            </Box>
          )}
        </Box>
        <ResponseTabs
          body={response?.body}
          headers={response?.headers || []}
          hasResponse={response !== undefined && response !== null}
        />
      </Box>
    </Box>
  );
}

export default Response;
