import { useState } from "react";
import { Button, IconButton } from "@mui/material";
import { Delete as DeleteIcon, Edit as EditIcon } from "@mui/icons-material";
import { DataGrid, type GridColDef } from "@mui/x-data-grid";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import ConfirmDialog from "@/components/ConfirmDialog";
import EmergencyRouteDialog from "@/components/EmergencyRouteDialog";
import Lines from "@/components/Lines";
import OneLine from "@/components/OneLine";
import QueryAlert from "@/components/QueryAlert";
import SectionHeader from "@/components/SectionHeader";
import TrunkStateChip from "@/components/TrunkStateChip";
import { useAuth } from "@/contexts/AuthContext";
import { errorMessage, useSnackbar } from "@/contexts/SnackbarContext";
import {
  coverage,
  deleteEmergencyRoute,
  type EmergencyRoute,
  listEmergencyRoutes,
} from "@/queries/emergency";
import { listSIPTrunks } from "@/queries/sipTrunks";
import { AUTO_ROW_GRID_SX } from "@/utils/layout";

export function RoutesTab() {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const auth = useAuth();
  const editable = auth.can("emergency:update");
  const [dialog, setDialog] = useState<{ route?: EmergencyRoute } | null>(null);
  const [deleting, setDeleting] = useState<EmergencyRoute | null>(null);

  const routes = useQuery({
    queryKey: ["emergency-routes"],
    queryFn: listEmergencyRoutes,
  });
  const trunks = useQuery({
    queryKey: ["sip-trunks"],
    queryFn: listSIPTrunks,
    enabled: auth.can("sip_trunk:read"),
  });

  const deletion = useMutation({
    mutationFn: (r: EmergencyRoute) => deleteEmergencyRoute(r.id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["emergency-routes"] });
      setDeleting(null);
      showSnackbar("Route deleted successfully.", "success");
    },
    onError: (error) => {
      setDeleting(null);
      showSnackbar(`Failed to delete: ${errorMessage(error)}`, "error");
    },
  });

  const trunk = (id: string) => trunks.data?.find((t) => t.id === id);
  const trunkName = (id: string) => trunk(id)?.name ?? id;
  const emergencyTrunks = (trunks.data ?? []).filter((t) => t.emergency);

  const columns: GridColDef<EmergencyRoute>[] = [
    { field: "name", headerName: "Name", flex: 0.6, minWidth: 140 },
    {
      field: "covers",
      headerName: "Covers",
      flex: 1,
      minWidth: 200,
      valueGetter: (_value, row) => coverage(row),
    },
    {
      field: "request_uri",
      headerName: "Request-URI",
      flex: 0.6,
      minWidth: 140,
      valueGetter: (_value, row) =>
        row.request_uri === "urn" ? "Service URN" : row.number,
    },
    {
      field: "trunks",
      headerName: "Trunks",
      flex: 1,
      minWidth: 200,
      valueGetter: (_value, row) => row.trunks.map(trunkName).join(", "),
      renderCell: ({ row }) => (
        <Lines
          items={row.trunks}
          itemKey={(id) => id}
          render={(id) => <OneLine text={trunkName(id)} />}
        />
      ),
    },
    {
      field: "state",
      headerName: "State",
      width: 120,
      sortable: false,
      renderCell: ({ row }) => (
        <Lines
          items={row.trunks}
          itemKey={(id) => id}
          render={(id) => {
            const state = trunk(id)?.status.state;
            return state && <TrunkStateChip state={state} />;
          }}
        />
      ),
    },
    {
      field: "actions",
      headerName: "Actions",
      width: 96,
      align: "right",
      headerAlign: "right",
      sortable: false,
      renderCell: ({ row }) => (
        <>
          <IconButton
            size="small"
            aria-label={`Edit route ${row.name}`}
            onClick={() => setDialog({ route: row })}
          >
            <EditIcon fontSize="small" color="primary" />
          </IconButton>
          <IconButton
            size="small"
            aria-label={`Delete route ${row.name}`}
            onClick={() => setDeleting(row)}
          >
            <DeleteIcon fontSize="small" color="primary" />
          </IconButton>
        </>
      ),
    },
  ];

  return (
    <>
      <SectionHeader
        id="emergency-routes-title"
        title={routes.data ? `Routes (${routes.data.length})` : "Routes"}
        description="Which PSAP trunk takes an emergency call, by the caller's cell. Calls from cells without a route take the default route."
        first
      >
        {editable && trunks.data && (
          <Button
            variant="contained"
            color="success"
            size="small"
            onClick={() => setDialog({})}
          >
            Create Route
          </Button>
        )}
      </SectionHeader>
      <QueryAlert query={routes} subject="Emergency routes" />
      <DataGrid<EmergencyRoute>
        aria-labelledby="emergency-routes-title"
        rows={routes.data ?? []}
        columns={
          editable ? columns : columns.filter((c) => c.field !== "actions")
        }
        loading={routes.isPending}
        getRowHeight={() => "auto"}
        localeText={{ noRowsLabel: "No routes." }}
        disableColumnSorting
        disableColumnFilter
        disableColumnMenu
        disableRowSelectionOnClick
        disableVirtualization
        hideFooter
        autoHeight
        sx={AUTO_ROW_GRID_SX}
      />
      {dialog && (
        <EmergencyRouteDialog
          route={dialog.route}
          trunks={emergencyTrunks}
          onClose={() => setDialog(null)}
        />
      )}
      {deleting && (
        <ConfirmDialog
          title="Delete"
          description={`Delete route ${deleting.name}?`}
          confirmLabel="Delete"
          pending={deletion.isPending}
          onConfirm={() => deletion.mutate(deleting)}
          onClose={() => setDeleting(null)}
        />
      )}
    </>
  );
}
