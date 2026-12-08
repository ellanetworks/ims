import { useMemo, useState } from "react";
import {
  Alert,
  Box,
  Button,
  Chip,
  FormControlLabel,
  FormControl,
  IconButton,
  InputLabel,
  MenuItem,
  Select,
  Stack,
  Switch,
  TextField,
  Tooltip,
  Typography,
} from "@mui/material";
import {
  DeleteOutlined as DeleteOutlineIcon,
  Edit as EditIcon,
  Refresh as RefreshIcon,
} from "@mui/icons-material";
import { DataGrid, type GridColDef } from "@mui/x-data-grid";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import ConfirmDialog from "@/components/ConfirmDialog";
import EditSIPMessageSettingsDialog from "@/components/EditSIPMessageSettingsDialog";
import PageHeader from "@/components/PageHeader";
import QueryAlert from "@/components/QueryAlert";
import DirectionCell, { DirectionIcon } from "@/components/SIPDirection";
import SIPMessageDrawer from "@/components/SIPMessageDrawer";
import TimeRangePicker, {
  RELATIVE_RANGES,
  timeRangeFilter,
  timeRangeParams,
} from "@/components/TimeRangePicker";
import { useAuth } from "@/contexts/AuthContext";
import { errorMessage, useSnackbar } from "@/contexts/SnackbarContext";
import { useDebouncedValue } from "@/hooks/useDebouncedValue";
import { useFilteredPagination } from "@/hooks/useFilteredPagination";
import { useSearchParamState } from "@/hooks/useSearchParamState";
import { useTimeRangeSearchParams } from "@/hooks/useTimeRangeSearchParams";
import {
  SIP_MESSAGE_ROLES,
  clearSIPMessages,
  getSIPMessage,
  getSIPMessageSettings,
  listSIPMessages,
  updateSIPMessageSettings,
  type SIPMessageSettings,
  type SIPMessageSettingsState,
  type SIPMessage,
  type SIPMessageDirection,
  type SIPMessageRole,
} from "@/queries/sipMessages";
import { formatTimestamp } from "@/utils/dates";
import { GRID_SX } from "@/utils/layout";
import {
  SIP_METHODS,
  STATUS_CLASSES,
  statusTextColor,
  formatPreciseClock,
  plural,
  peerOf,
  roleLabels,
  uriUser,
} from "@/utils/sipMessages";

const SEARCH_DEBOUNCE_MS = 300;

const PAGE_SIZE_OPTIONS = [50, 100];

const DEFAULT_RANGE = "1h";

const ANY = "";

function Truncated({ text, full }: { text: string; full?: string }) {
  return (
    <Tooltip title={full ?? text} arrow>
      <Box
        component="span"
        sx={{
          minWidth: 0,
          overflow: "hidden",
          textOverflow: "ellipsis",
          whiteSpace: "nowrap",
        }}
      >
        {text}
      </Box>
    </Tooltip>
  );
}

const shortCallID = (id: string) => (id.length > 8 ? id.slice(0, 8) : id);

const columns: GridColDef<SIPMessage>[] = [
  {
    field: "timestamp",
    headerName: "Time",
    width: 110,
    renderCell: ({ row }) => (
      <Tooltip title={formatTimestamp(row.timestamp)} arrow>
        <Box component="span" sx={{ fontVariantNumeric: "tabular-nums" }}>
          {formatPreciseClock(row.timestamp)}
        </Box>
      </Tooltip>
    ),
  },
  {
    field: "role",
    headerName: "Function",
    width: 100,
    valueGetter: (_value, row) => roleLabels[row.role],
  },
  {
    field: "direction",
    headerName: "Direction",
    width: 110,
    headerAlign: "center",
    renderCell: ({ row }) => <DirectionCell direction={row.direction} />,
  },
  {
    field: "peer",
    headerName: "Peer",
    width: 140,
    renderCell: ({ row }) => <Truncated text={peerOf(row)} full={row.remote} />,
  },
  {
    field: "method",
    headerName: "Method",
    width: 110,
  },
  {
    field: "status",
    headerName: "Status",
    width: 80,
    renderCell: ({ row }) =>
      row.status === undefined ? null : (
        <Tooltip title={row.reason ?? ""} arrow>
          <Box
            component="span"
            sx={{ fontWeight: 600, color: statusTextColor(row.status) }}
          >
            {row.status}
          </Box>
        </Tooltip>
      ),
  },
  {
    field: "from",
    headerName: "From",
    flex: 1,
    minWidth: 120,
    renderCell: ({ row }) => (
      <Truncated text={uriUser(row.from) ?? "—"} full={row.from} />
    ),
  },
  {
    field: "to",
    headerName: "To",
    flex: 1,
    minWidth: 120,
    renderCell: ({ row }) => (
      <Truncated text={uriUser(row.to) ?? "—"} full={row.to} />
    ),
  },
  {
    field: "call_id",
    headerName: "Call-ID",
    width: 100,
    renderCell: ({ row }) => (
      <Truncated text={shortCallID(row.call_id)} full={row.call_id} />
    ),
  },
];

const gridSx = {
  ...GRID_SX,
  "& .MuiDataGrid-row": { cursor: "pointer" },
  "& .MuiDataGrid-cell": {
    ...GRID_SX["& .MuiDataGrid-cell"],
    display: "flex",
    alignItems: "center",
    py: 0.5,
    overflowWrap: "anywhere",
  },
};

const settingsOf = (s: SIPMessageSettingsState): SIPMessageSettings => ({
  enabled: s.enabled,
  retention_days: s.retention_days,
  max_size_gb: s.max_size_gb,
});

const isRole = (v: string): v is SIPMessageRole =>
  SIP_MESSAGE_ROLES.includes(v as SIPMessageRole);

const isDirection = (v: string): v is SIPMessageDirection =>
  v === "received" || v === "sent";

export default function SIPMessages() {
  const auth = useAuth();
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [callId, setCallId] = useSearchParamState("call_id");
  const [search, setSearch] = useSearchParamState("search");
  const [method, setMethod] = useSearchParamState("method");
  const [statusParam, setStatus] = useSearchParamState("status");
  const [roleParam, setRole] = useSearchParamState("role");
  const [directionParam, setDirection] = useSearchParamState("direction");
  const [timeRange, setTimeRange] = useTimeRangeSearchParams({
    defaultPreset: DEFAULT_RANGE,
  });
  const [selected, setSelected] = useState<SIPMessage | null>(null);
  const [editing, setEditing] = useState(false);
  const [clearing, setClearing] = useState(false);

  const role = isRole(roleParam) ? roleParam : undefined;
  const direction = isDirection(directionParam) ? directionParam : undefined;
  const debouncedSearch = useDebouncedValue(search.trim(), SEARCH_DEBOUNCE_MS);
  const status = STATUS_CLASSES.some((c) => c.value === statusParam)
    ? statusParam
    : ANY;
  const timeFilter = useMemo(() => timeRangeFilter(timeRange), [timeRange]);

  const filter = {
    callId,
    search: debouncedSearch,
    method,
    status,
    role,
    direction,
    ...timeFilter,
  };
  const [pagination, setPagination] = useFilteredPagination(
    filter,
    PAGE_SIZE_OPTIONS[0],
  );

  const messages = useQuery({
    queryKey: ["sip-messages", filter, pagination],
    queryFn: () =>
      listSIPMessages({
        callId: filter.callId || undefined,
        search: filter.search,
        method: filter.method,
        status: filter.status,
        role,
        direction,
        ...timeRangeParams(timeFilter, { ranges: RELATIVE_RANGES }),
        page: pagination.page + 1,
        perPage: pagination.pageSize,
      }),
    placeholderData: (prev) => prev,
  });
  const { data, isFetching } = messages;

  const settings = useQuery({
    queryKey: ["sip-message-settings"],
    queryFn: getSIPMessageSettings,
  });

  const detail = useQuery({
    queryKey: ["sip-message", selected?.id],
    queryFn: () => getSIPMessage(selected?.id ?? 0),
    enabled: selected !== null,
    staleTime: Infinity,
  });

  const toggle = useMutation({
    mutationFn: updateSIPMessageSettings,
    onSuccess: (updated) => {
      queryClient.setQueryData(["sip-message-settings"], updated);
    },
    onError: (e) => showSnackbar(errorMessage(e), "error"),
  });

  const clear = useMutation({
    mutationFn: clearSIPMessages,
    onSuccess: ({ deleted }) => {
      showSnackbar(`Deleted ${plural(deleted, "message")}.`, "success");
      setClearing(false);
      void queryClient.invalidateQueries({ queryKey: ["sip-messages"] });
      void queryClient.invalidateQueries({
        queryKey: ["sip-message-settings"],
      });
    },
    onError: (e) => showSnackbar(errorMessage(e), "error"),
  });

  const refresh = () => {
    void messages.refetch();
    void settings.refetch();
  };

  const s = settings.data;

  return (
    <Box component="section" aria-labelledby="sip-messages-title">
      <PageHeader
        id="sip-messages-title"
        title="SIP Messages"
        parent={{ label: "Calls", to: "/calls" }}
        description="Review SIP messages exchanged between Ella IMS and phones, SIP trunks, application servers and other networks. These messages are useful for troubleshooting."
      />
      <Stack
        direction={{ xs: "column", sm: "row" }}
        sx={{
          mb: 2,
          gap: 2,
          flexWrap: "wrap",
          alignItems: { xs: "flex-start", sm: "center" },
        }}
      >
        <TimeRangePicker
          value={timeRange}
          onChange={setTimeRange}
          ranges={RELATIVE_RANGES}
        />
        <TextField
          label="Search"
          size="small"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Call-ID, number, IMSI or URI"
          sx={{ flex: "1 1 180px", minWidth: 180 }}
        />
        {callId && (
          <Tooltip title={callId} arrow>
            <Chip
              label={`Call-ID: ${shortCallID(callId)}`}
              onDelete={() => setCallId("")}
            />
          </Tooltip>
        )}
        <FormControl size="small" sx={{ flex: "0 0 auto", width: 130 }}>
          <InputLabel id="method-filter-label">Method</InputLabel>
          <Select
            labelId="method-filter-label"
            label="Method"
            value={method}
            onChange={(e) => setMethod(e.target.value)}
          >
            <MenuItem value={ANY}>Any</MenuItem>
            {SIP_METHODS.map((m) => (
              <MenuItem key={m} value={m}>
                {m}
              </MenuItem>
            ))}
          </Select>
        </FormControl>
        <FormControl size="small" sx={{ flex: "0 0 auto", width: 180 }}>
          <InputLabel id="status-filter-label">Status</InputLabel>
          <Select
            labelId="status-filter-label"
            label="Status"
            value={status}
            onChange={(e) => setStatus(e.target.value)}
          >
            <MenuItem value={ANY}>Any</MenuItem>
            {STATUS_CLASSES.map((c) => (
              <MenuItem key={c.value} value={c.value}>
                {c.label}
              </MenuItem>
            ))}
          </Select>
        </FormControl>
        <FormControl size="small" sx={{ flex: "0 0 auto", width: 130 }}>
          <InputLabel id="role-filter-label">Function</InputLabel>
          <Select
            labelId="role-filter-label"
            label="Function"
            value={role ?? ANY}
            onChange={(e) => setRole(e.target.value)}
          >
            <MenuItem value={ANY}>Any</MenuItem>
            {SIP_MESSAGE_ROLES.map((r) => (
              <MenuItem key={r} value={r}>
                {roleLabels[r]}
              </MenuItem>
            ))}
          </Select>
        </FormControl>
        <FormControl size="small" sx={{ flex: "0 0 auto", width: 160 }}>
          <InputLabel id="direction-filter-label">Direction</InputLabel>
          <Select
            labelId="direction-filter-label"
            label="Direction"
            value={direction ?? ANY}
            onChange={(e) => setDirection(e.target.value)}
          >
            <MenuItem value={ANY}>Any</MenuItem>
            {(["received", "sent"] as const).map((d) => (
              <MenuItem key={d} value={d}>
                <Box
                  sx={{
                    display: "flex",
                    alignItems: "center",
                    justifyContent: "space-between",
                    gap: 1,
                    width: "100%",
                  }}
                >
                  {d === "received" ? "Received" : "Sent"}
                  <DirectionIcon direction={d} />
                </Box>
              </MenuItem>
            ))}
          </Select>
        </FormControl>
      </Stack>
      <Box sx={{ display: "flex", alignItems: "center", gap: 2, mb: 2 }}>
        <Button
          variant="outlined"
          size="small"
          startIcon={<RefreshIcon />}
          onClick={refresh}
        >
          Refresh
        </Button>
        {auth.can("sip_message:clear") && (
          <Button
            variant="outlined"
            color="error"
            size="small"
            startIcon={<DeleteOutlineIcon />}
            onClick={() => setClearing(true)}
            disabled={!data || data.total_count === 0}
          >
            Clear All
          </Button>
        )}
        <Box sx={{ flex: 1 }} />
        <FormControlLabel
          control={
            <Switch
              size="small"
              checked={s?.enabled ?? false}
              onChange={(_e, checked) =>
                s && toggle.mutate({ ...settingsOf(s), enabled: checked })
              }
              disabled={
                !s ||
                !auth.can("sip_message:update_settings") ||
                toggle.isPending
              }
              slotProps={{ input: { "aria-label": "store SIP messages" } }}
            />
          }
          label={
            <Typography variant="body2" color="textSecondary">
              Store messages
            </Typography>
          }
          sx={{ mr: 0 }}
        />
        <Typography
          variant="body2"
          color="textSecondary"
          sx={{ display: "flex", alignItems: "center", gap: 0.5 }}
        >
          Retention:{" "}
          <strong>{s ? plural(s.retention_days, "day") : "…"}</strong>
          {s && auth.can("sip_message:update_settings") && (
            <IconButton
              aria-label="edit SIP message retention"
              size="small"
              color="primary"
              onClick={() => setEditing(true)}
            >
              <EditIcon fontSize="small" />
            </IconButton>
          )}
        </Typography>
      </Box>
      {s && !s.enabled && (
        <Alert severity="info" sx={{ mb: 2 }}>
          SIP messages are not being stored. Signalling is not recorded until
          storage is turned back on. Messages already stored are kept until the
          retention period removes them.
        </Alert>
      )}
      {s?.status.throttled && (
        <Alert severity="warning" sx={{ mb: 2 }}>
          Capture cannot keep up: some messages were not recorded (
          {s.status.dropped_total} in total since Ella IMS started).
        </Alert>
      )}
      <QueryAlert query={messages} subject="SIP messages" />
      <QueryAlert query={settings} subject="SIP message capture settings" />
      <DataGrid<SIPMessage>
        aria-labelledby="sip-messages-title"
        rows={data?.items ?? []}
        columns={columns}
        rowCount={data?.total_count ?? 0}
        loading={data === undefined && isFetching}
        paginationMode="server"
        paginationModel={pagination}
        onPaginationModelChange={setPagination}
        pageSizeOptions={PAGE_SIZE_OPTIONS}
        onRowClick={({ row }) => setSelected(row)}
        onCellKeyDown={({ row }, event) => {
          if (event.key === "Enter") setSelected(row);
        }}
        density="compact"
        disableColumnSorting
        disableColumnFilter
        disableColumnMenu
        disableRowSelectionOnClick
        disableVirtualization
        autoHeight
        localeText={{ noRowsLabel: "No SIP messages." }}
        sx={gridSx}
      />
      <SIPMessageDrawer
        message={selected}
        detail={detail}
        onClose={() => setSelected(null)}
      />
      {editing && s && (
        <EditSIPMessageSettingsDialog
          settings={s}
          onClose={() => setEditing(false)}
        />
      )}
      {clearing && (
        <ConfirmDialog
          title="Clear All SIP Messages"
          description="Are you sure you want to clear all SIP messages stored on this node? This action cannot be undone."
          confirmLabel="Clear All"
          pendingLabel="Clearing…"
          pending={clear.isPending}
          onConfirm={() => clear.mutate()}
          onClose={() => setClearing(false)}
        />
      )}
    </Box>
  );
}
