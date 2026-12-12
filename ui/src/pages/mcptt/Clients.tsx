import { Chip } from "@mui/material";
import { DataGrid, type GridColDef } from "@mui/x-data-grid";
import QueryAlert from "@/components/QueryAlert";
import { useMCPTTLive, useMCPTTSettings } from "@/hooks/useMCPTT";
import { GRID_SX } from "@/utils/layout";
import { formatTimestamp } from "@/utils/dates";
import { sameIdentity, shortID, userLabel } from "@/utils/mcptt";

const sx = {
  ...GRID_SX,
  "& .MuiDataGrid-cell": {
    ...GRID_SX["& .MuiDataGrid-cell"],
    display: "flex",
    alignItems: "center",
    py: 1,
    overflowWrap: "anywhere",
  },
};

interface Client {
  id: string;
  impu: string;
  user?: string;
  since?: string;
  expires: string;
}

const clientLabel = (impu: string) => impu.replace(/^sips?:/i, "");

export function ClientsTab() {
  const { users, domain } = useMCPTTSettings();
  const { registrations, unauthorised } = useMCPTTLive();

  const nameOf = (id: string) => {
    const u = users.data?.find((x) => sameIdentity(x.mcptt_id, id));
    return u ? userLabel(u, domain) : shortID(id, domain);
  };

  const rows: Client[] = [
    ...(registrations.data ?? []).map((r) => ({
      id: `client:${r.client_id}`,
      impu: r.impu,
      user: r.mcptt_id,
      since: r.since,
      expires: r.expires_at,
    })),
    ...(unauthorised.data ?? []).map((r) => ({
      id: `impu:${r.impu}`,
      impu: r.impu,
      expires: r.expires_at,
    })),
  ].sort((a, b) => clientLabel(a.impu).localeCompare(clientLabel(b.impu)));

  const columns: GridColDef<Client>[] = [
    {
      field: "impu",
      headerName: "IMS Identity",
      flex: 2,
      minWidth: 240,
      valueGetter: (_v, row) => clientLabel(row.impu),
    },
    {
      field: "user",
      headerName: "User",
      flex: 1,
      minWidth: 120,
      valueGetter: (_v, row) => (row.user ? nameOf(row.user) : "—"),
    },
    {
      field: "status",
      headerName: "Status",
      width: 140,
      renderCell: ({ row }) =>
        row.user ? (
          <Chip size="small" color="success" label="Signed in" />
        ) : (
          <Chip size="small" variant="outlined" label="Not signed in" />
        ),
    },
    {
      field: "since",
      headerName: "Signed In",
      width: 200,
      valueGetter: (_v, row) => (row.since ? formatTimestamp(row.since) : "—"),
    },
    {
      field: "expires",
      headerName: "Registration Expires",
      width: 200,
      valueGetter: (_v, row) => formatTimestamp(row.expires),
    },
  ];

  return (
    <>
      <QueryAlert query={registrations} subject="clients" />
      <QueryAlert query={unauthorised} subject="clients not signed in" />
      <DataGrid<Client>
        aria-label="Clients"
        rows={rows}
        columns={columns}
        getRowId={(row) => row.id}
        getRowHeight={() => "auto"}
        loading={registrations.isPending || unauthorised.isPending}
        initialState={{ pagination: { paginationModel: { pageSize: 25 } } }}
        pageSizeOptions={[25, 50, 100]}
        disableColumnFilter
        disableColumnMenu
        disableRowSelectionOnClick
        disableVirtualization
        autoHeight
        localeText={{ noRowsLabel: "No clients." }}
        sx={sx}
      />
    </>
  );
}
