import { useApolloClient } from "@apollo/client";
import ContentCopyIcon from "@mui/icons-material/ContentCopy";
import {
  Alert,
  Box,
  Button,
  CircularProgress,
  FormControl,
  FormHelperText,
  IconButton,
  InputAdornment,
  MenuItem,
  Snackbar,
  Tab,
  Tabs,
  TextField,
  TextFieldProps,
  Tooltip,
  Typography,
} from "@mui/material";
import MaterialLink from "@mui/material/Link";
import { useEffect, useState } from "react";

import { useActiveProject } from "lib/ActiveProjectContext";
import { authedFetch, getToken } from "lib/auth";
import Link from "lib/components/Link";
import TabPanel from "lib/components/TabPanel";
import { ActiveProjectDocument, useUpdateInterceptSettingsMutation } from "lib/graphql/generated";
import { withoutTypename } from "lib/graphql/omitTypename";

enum TabValue {
  Intercept = "intercept",
  Application = "application",
}

interface AppConfig {
  host: string;
  port: number;
  logLevel: string;
  maxBodyBytes: number;
  redactHeaders?: string[];
}

interface AppSettings extends AppConfig {
  effective: AppConfig;
  restartRequired: boolean;
}

async function readAppSettings(res: Response): Promise<AppSettings> {
  if (!res.ok) {
    throw new Error((await res.text()).trim() || `Settings request failed (${res.status}).`);
  }
  return res.json();
}

const logLevels = ["debug", "info", "warn", "error"];

function FilterTextField(props: TextFieldProps): JSX.Element {
  return (
    <TextField
      color="primary"
      variant="outlined"
      InputProps={{
        sx: { fontFamily: "'JetBrains Mono', monospace" },
        autoCorrect: "false",
        spellCheck: "false",
      }}
      InputLabelProps={{
        shrink: true,
      }}
      margin="normal"
      sx={{ mr: 1 }}
      {...props}
    />
  );
}

export default function Settings(): JSX.Element {
  const client = useApolloClient();
  const activeProject = useActiveProject();
  const [updateInterceptSettings, updateIntercepSettingsResult] = useUpdateInterceptSettingsMutation({
    onCompleted(data) {
      client.cache.updateQuery({ query: ActiveProjectDocument }, (cachedData) => ({
        activeProject: {
          ...cachedData.activeProject,
          settings: {
            ...cachedData.activeProject.settings,
            intercept: data.updateInterceptSettings,
          },
        },
      }));

      setInterceptReqFilter(data.updateInterceptSettings.requestFilter || "");
      setInterceptResFilter(data.updateInterceptSettings.responseFilter || "");
      setSettingsUpdatedOpen(true);
    },
  });

  const [interceptReqFilter, setInterceptReqFilter] = useState("");
  const [interceptResFilter, setInterceptResFilter] = useState("");

  useEffect(() => {
    setInterceptReqFilter(activeProject?.settings.intercept.requestFilter || "");
  }, [activeProject?.settings.intercept.requestFilter]);

  useEffect(() => {
    setInterceptResFilter(activeProject?.settings.intercept.responseFilter || "");
  }, [activeProject?.settings.intercept.responseFilter]);

  const handleInterceptReqFilter = () => {
    if (!activeProject) return;
    updateInterceptSettings({
      variables: {
        input: {
          ...withoutTypename(activeProject.settings.intercept),
          requestFilter: interceptReqFilter,
        },
      },
    });
  };

  const handleInterceptResFilter = () => {
    if (!activeProject) return;
    updateInterceptSettings({
      variables: {
        input: {
          ...withoutTypename(activeProject.settings.intercept),
          responseFilter: interceptResFilter,
        },
      },
    });
  };

  // Application config state.
  const [appConfig, setAppConfig] = useState<AppConfig>({
    host: "127.0.0.1",
    port: 8080,
    logLevel: "info",
    maxBodyBytes: 10 * 1024 * 1024,
  });
  // Raw comma-separated input for redactHeaders; parsed into an array on save so
  // the separator stays typeable while editing.
  const [redactHeadersInput, setRedactHeadersInput] = useState("");
  const [appConfigLoading, setAppConfigLoading] = useState(false);
  const [appConfigSaving, setAppConfigSaving] = useState(false);
  const [effectiveConfig, setEffectiveConfig] = useState<AppConfig | null>(null);
  const [restartRequired, setRestartRequired] = useState(false);
  const [appConfigError, setAppConfigError] = useState<string | null>(null);

  const applyAppSettings = ({ effective, restartRequired, ...saved }: AppSettings) => {
    setAppConfig(saved);
    setEffectiveConfig(effective);
    setRestartRequired(restartRequired);
    setRedactHeadersInput((saved.redactHeaders ?? []).join(", "));
  };

  useEffect(() => {
    setAppConfigLoading(true);
    authedFetch("/api/settings")
      .then(readAppSettings)
      .then(applyAppSettings)
      .catch((err: unknown) =>
        setAppConfigError(err instanceof Error ? err.message : "Failed to load application settings.")
      )
      .finally(() => setAppConfigLoading(false));
  }, []);

  const handleAppConfigSave = () => {
    setAppConfigSaving(true);
    setAppConfigError(null);
    const redactHeaders = redactHeadersInput
      .split(",")
      .map((s) => s.trim())
      .filter((s) => s.length > 0);
    authedFetch("/api/settings", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ...appConfig, redactHeaders }),
    })
      .then(readAppSettings)
      .then(applyAppSettings)
      .catch((err: unknown) =>
        setAppConfigError(err instanceof Error ? err.message : "Failed to save application settings.")
      )
      .finally(() => setAppConfigSaving(false));
  };

  const [adminToken, setAdminToken] = useState("");
  const [tokenCopied, setTokenCopied] = useState(false);
  useEffect(() => {
    getToken().then(setAdminToken);
  }, []);
  const handleCopyToken = async () => {
    await navigator.clipboard.writeText(adminToken);
    setTokenCopied(true);
    setTimeout(() => setTokenCopied(false), 2000);
  };

  const [tabValue, setTabValue] = useState(TabValue.Intercept);
  const [settingsUpdatedOpen, setSettingsUpdatedOpen] = useState(false);

  const handleSettingsUpdatedClose = (_: Event | React.SyntheticEvent, reason?: string) => {
    if (reason === "clickaway") return;
    setSettingsUpdatedOpen(false);
  };

  const tabSx = { textTransform: "none" };

  return (
    <Box p={4}>
      <Snackbar open={settingsUpdatedOpen} autoHideDuration={3000} onClose={handleSettingsUpdatedClose}>
        <Alert onClose={handleSettingsUpdatedClose} severity="info">
          Intercept settings have been updated.
        </Alert>
      </Snackbar>

      <Typography variant="h4" sx={{ mb: 2 }}>
        Settings
      </Typography>
      <Typography paragraph sx={{ mb: 4 }}>
        Settings allow you to tweak the behaviour of Lynx&apos;s features.
      </Typography>

      <Box>
        <Tabs
          value={tabValue}
          onChange={(_, value) => setTabValue(value)}
          sx={{ borderBottom: 1, borderColor: "divider" }}
        >
          <Tab value={TabValue.Intercept} label="Intercept" sx={tabSx} />
          <Tab value={TabValue.Application} label="Application" sx={tabSx} />
        </Tabs>

        <TabPanel value={TabValue.Intercept} selected={tabValue} sx={{ px: 0 }}>
          <Typography variant="h5" sx={{ mb: 2 }}>
            Project settings
          </Typography>
          {!activeProject && (
            <Typography paragraph>
              There is no project active. To configure project settings, first{" "}
              <Link href="/projects">open a project</Link>.
            </Typography>
          )}
          {activeProject && (
            <>
              <Typography variant="h6" sx={{ mt: 3, mb: 1 }}>
                Request filter
              </Typography>
              <form>
                <FormControl sx={{ width: "50%" }}>
                  <FilterTextField
                    label="Request filter"
                    placeholder={`Example: method = "GET" OR url =~ "/foobar"`}
                    value={interceptReqFilter}
                    onChange={(e) => setInterceptReqFilter(e.target.value)}
                  />
                  <FormHelperText>
                    Filter expression to match incoming requests on. When set, only matching requests are intercepted.{" "}
                    <MaterialLink href="https://github.com/lorenzocamilli/lynx" target="_blank">
                      Read docs.
                    </MaterialLink>
                  </FormHelperText>
                </FormControl>
                <Button
                  type="submit"
                  variant="text"
                  color="primary"
                  size="large"
                  sx={{ mt: 2, py: 1.8 }}
                  onClick={handleInterceptReqFilter}
                  disabled={updateIntercepSettingsResult.loading}
                  startIcon={updateIntercepSettingsResult.loading ? <CircularProgress size={22} /> : undefined}
                >
                  Update
                </Button>
              </form>

              <Typography variant="h6" sx={{ mt: 3, mb: 1 }}>
                Response filter
              </Typography>
              <form>
                <FormControl sx={{ width: "50%" }}>
                  <FilterTextField
                    label="Response filter"
                    placeholder={`Example: statusCode =~ "^2" OR body =~ "foobar"`}
                    value={interceptResFilter}
                    onChange={(e) => setInterceptResFilter(e.target.value)}
                  />
                  <FormHelperText>
                    Filter expression to match received responses on. When set, only matching responses are intercepted.{" "}
                    <MaterialLink href="https://github.com/lorenzocamilli/lynx" target="_blank">
                      Read docs.
                    </MaterialLink>
                  </FormHelperText>
                </FormControl>
                <Button
                  type="submit"
                  variant="text"
                  color="primary"
                  size="large"
                  sx={{ mt: 2, py: 1.8 }}
                  onClick={handleInterceptResFilter}
                  disabled={updateIntercepSettingsResult.loading}
                  startIcon={updateIntercepSettingsResult.loading ? <CircularProgress size={22} /> : undefined}
                >
                  Update
                </Button>
              </form>
            </>
          )}
        </TabPanel>

        <TabPanel value={TabValue.Application} selected={tabValue} sx={{ px: 0 }}>
          <Typography variant="h5" sx={{ mb: 2 }}>
            Application settings
          </Typography>
          <Typography paragraph color="text.secondary" sx={{ mb: 3 }}>
            The form shows saved settings. Changes take effect only after restarting Lynx.
          </Typography>

          {restartRequired && (
            <Alert severity="warning" sx={{ mb: 3 }}>
              Settings saved. Restart Lynx for the changes to take effect.
            </Alert>
          )}

          {effectiveConfig && (
            <Box sx={{ mb: 3 }}>
              <Typography variant="subtitle2">Currently effective (until restart)</Typography>
              <Typography variant="body2" component="pre" sx={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
                {JSON.stringify(effectiveConfig, null, 2)}
              </Typography>
            </Box>
          )}

          {appConfigError && (
            <Alert severity="error" sx={{ mb: 3 }} onClose={() => setAppConfigError(null)}>
              {appConfigError}
            </Alert>
          )}

          <Typography variant="h6" sx={{ mt: 3, mb: 1 }}>
            Admin token
          </Typography>
          <Typography paragraph color="text.secondary" sx={{ mb: 2 }}>
            Required for all API requests. Stored in <code>~/.lynx/token</code> and printed to the terminal at startup.
          </Typography>
          <Box sx={{ maxWidth: 480, mb: 4 }}>
            <TextField
              label="Access token"
              value={adminToken}
              variant="outlined"
              fullWidth
              slotProps={{
                input: {
                  readOnly: true,
                  sx: { fontFamily: "var(--font-code)", fontSize: "0.8rem" },
                  endAdornment: (
                    <InputAdornment position="end">
                      <Tooltip title={tokenCopied ? "Copied!" : "Copy token"}>
                        <IconButton onClick={handleCopyToken} edge="end">
                          <ContentCopyIcon fontSize="small" />
                        </IconButton>
                      </Tooltip>
                    </InputAdornment>
                  ),
                },
              }}
            />
          </Box>

          <Typography variant="h6" sx={{ mb: 1 }}>
            Network
          </Typography>

          {appConfigLoading ? (
            <CircularProgress />
          ) : (
            <Box component="form" sx={{ display: "flex", flexDirection: "column", maxWidth: 480, gap: 2 }}>
              <TextField
                label="Listen address"
                helperText='Host the proxy binds to. Use "127.0.0.1" (default, localhost only) or "0.0.0.0" to expose on all interfaces.'
                value={appConfig.host}
                onChange={(e) => setAppConfig((c) => ({ ...c, host: e.target.value }))}
                slotProps={{ inputLabel: { shrink: true } }}
                variant="outlined"
                fullWidth
              />
              {appConfig.host === "0.0.0.0" && (
                <Alert severity="warning" sx={{ mt: -1 }}>
                  Binding to 0.0.0.0 exposes the admin UI and captured traffic to your entire network.
                </Alert>
              )}
              <TextField
                label="Listen port"
                helperText="Port the proxy listens on (1–65535)."
                type="number"
                value={appConfig.port}
                onChange={(e) => setAppConfig((c) => ({ ...c, port: parseInt(e.target.value, 10) }))}
                slotProps={{ inputLabel: { shrink: true }, htmlInput: { min: 1, max: 65535 } }}
                variant="outlined"
                fullWidth
              />
              <TextField
                select
                label="Log level"
                helperText="Minimum severity written to the server log."
                value={appConfig.logLevel ?? "info"}
                onChange={(e) => setAppConfig((c) => ({ ...c, logLevel: e.target.value }))}
                slotProps={{ inputLabel: { shrink: true } }}
                variant="outlined"
                fullWidth
              >
                {logLevels.map((level) => (
                  <MenuItem key={level} value={level}>
                    {level}
                  </MenuItem>
                ))}
              </TextField>
              <TextField
                label="Maximum logged body bytes"
                helperText="Positive byte limit per captured request or response body. Does not truncate forwarded traffic."
                type="number"
                value={appConfig.maxBodyBytes}
                onChange={(e) => setAppConfig((c) => ({ ...c, maxBodyBytes: Number(e.target.value) }))}
                slotProps={{ inputLabel: { shrink: true }, htmlInput: { min: 1, step: 1 } }}
                variant="outlined"
                fullWidth
              />
              <TextField
                label="Redact headers"
                helperText="Comma-separated header names masked in stored logs (e.g. Authorization, Cookie). Leave empty to store captured traffic verbatim."
                value={redactHeadersInput}
                onChange={(e) => setRedactHeadersInput(e.target.value)}
                slotProps={{ inputLabel: { shrink: true } }}
                variant="outlined"
                fullWidth
              />
              <Alert severity="info" sx={{ mt: -1 }}>
                Captured traffic (headers and bodies) is stored unencrypted in <code>~/.lynx/lynx.db</code>. Redact
                headers above, or see{" "}
                <MaterialLink
                  href="https://github.com/lorenzocamilli/lynx/blob/main/SECURITY.md"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  SECURITY.md
                </MaterialLink>{" "}
                for the full data-handling posture.
              </Alert>
              <Box>
                <Button
                  variant="contained"
                  color="primary"
                  onClick={handleAppConfigSave}
                  disabled={appConfigSaving || !effectiveConfig}
                  startIcon={appConfigSaving ? <CircularProgress size={18} /> : undefined}
                >
                  Save settings
                </Button>
              </Box>
            </Box>
          )}
        </TabPanel>
      </Box>
    </Box>
  );
}
