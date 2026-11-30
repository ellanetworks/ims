import { useState } from "react";
import { Alert, Box, Button, IconButton, Skeleton } from "@mui/material";
import { Delete as DeleteIcon, Edit as EditIcon } from "@mui/icons-material";
import { DataGrid, type GridColDef } from "@mui/x-data-grid";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import ConfirmDialog from "@/components/ConfirmDialog";
import {
  EmergencyNumberDialog,
  type EmergencySetting,
  EmergencySettingDialog,
  EmergencyURNDialog,
} from "@/components/EmergencyDialogs";
import PageHeader from "@/components/PageHeader";
import QueryAlert from "@/components/QueryAlert";
import SectionHeader from "@/components/SectionHeader";
import SettingsTable from "@/components/SettingsTable";
import { useAuth } from "@/contexts/AuthContext";
import { errorMessage, useSnackbar } from "@/contexts/SnackbarContext";
import {
  actionLabels,
  type Emergency as EmergencySettings,
  type EmergencyNumber,
  getEmergency,
  SOS_URN,
  updateEmergency,
} from "@/queries/emergency";
import { GRID_SX } from "@/utils/layout";

type Deletion =
  { kind: "number"; number: EmergencyNumber } | { kind: "urn"; urn: string };

const without = (e: EmergencySettings, d: Deletion): EmergencySettings =>
  d.kind === "number"
    ? { ...e, numbers: e.numbers.filter((n) => n.number !== d.number.number) }
    : { ...e, service_urns: e.service_urns.filter((u) => u !== d.urn) };

const deletionName = (d: Deletion) =>
  d.kind === "number" ? `number ${d.number.number}` : `service URN ${d.urn}`;

export default function Emergency() {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const editable = useAuth().can("emergency:update");
  const [setting, setSetting] = useState<EmergencySetting | null>(null);
  const [numberDialog, setNumberDialog] = useState<{
    number?: EmergencyNumber;
  } | null>(null);
  const [creatingURN, setCreatingURN] = useState(false);
  const [deleting, setDeleting] = useState<Deletion | null>(null);

  const emergency = useQuery({
    queryKey: ["emergency"],
    queryFn: getEmergency,
  });
  const e = emergency.data;

  const deletion = useMutation({
    mutationFn: (d: Deletion) => updateEmergency(without(e!, d)),
    onSuccess: (updated, d) => {
      queryClient.setQueryData(["emergency"], updated);
      setDeleting(null);
      showSnackbar(`Deleted ${deletionName(d)}.`, "success");
    },
    onError: (error) => {
      setDeleting(null);
      showSnackbar(`Failed to delete: ${errorMessage(error)}`, "error");
    },
  });

  const edit = (s: EmergencySetting) =>
    e && editable ? () => setSetting(s) : undefined;

  const numberColumns: GridColDef<EmergencyNumber>[] = [
    { field: "number", headerName: "Number", flex: 0.3, minWidth: 100 },
    { field: "service_urn", headerName: "Service URN", flex: 1, minWidth: 200 },
    {
      field: "action",
      headerName: "Action",
      flex: 0.5,
      minWidth: 160,
      valueGetter: (_value, row) => actionLabels[row.action],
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
            aria-label={`Edit number ${row.number}`}
            onClick={() => setNumberDialog({ number: row })}
          >
            <EditIcon fontSize="small" color="primary" />
          </IconButton>
          <IconButton
            size="small"
            aria-label={`Delete number ${row.number}`}
            onClick={() => setDeleting({ kind: "number", number: row })}
          >
            <DeleteIcon fontSize="small" color="primary" />
          </IconButton>
        </>
      ),
    },
  ];

  const urnColumns: GridColDef<{ id: string }>[] = [
    { field: "id", headerName: "Service URN", flex: 1, minWidth: 200 },
    {
      field: "actions",
      headerName: "Actions",
      width: 96,
      align: "right",
      headerAlign: "right",
      sortable: false,
      renderCell: ({ row }) =>
        row.id !== SOS_URN && (
          <IconButton
            size="small"
            aria-label={`Delete service URN ${row.id}`}
            onClick={() => setDeleting({ kind: "urn", urn: row.id })}
          >
            <DeleteIcon fontSize="small" color="primary" />
          </IconButton>
        ),
    },
  ];

  const editableOnly = <T extends object>(columns: GridColDef<T>[]) =>
    editable ? columns : columns.filter((c) => c.field !== "actions");

  const grid = {
    disableColumnSorting: true,
    disableColumnFilter: true,
    disableColumnMenu: true,
    disableRowSelectionOnClick: true,
    disableVirtualization: true,
    hideFooter: true,
    autoHeight: true,
    sx: GRID_SX,
  };

  return (
    <Box component="section" aria-labelledby="emergency-title">
      <PageHeader
        id="emergency-title"
        title="Emergency Calls"
        description="Which numbers and URNs are emergency calls, and how the IMS answers them."
      />

      <SectionHeader
        id="emergency-settings-title"
        title="Settings"
        description="How the IMS answers emergency calls and emergency registrations."
        first
      />
      <QueryAlert query={emergency} subject="Emergency settings" />
      {e && !e.enabled && (
        <Alert severity="info" sx={{ mb: 2 }}>
          Emergency calls are off: phones are asked to call another way.
        </Alert>
      )}
      <SettingsTable
        label="Emergency settings"
        loading={emergency.isPending}
        rows={[
          {
            label: "Emergency Calls",
            help: "When off, emergency calls get a 380 (Alternative Service) and emergency registrations are refused.",
            value: e && (e.enabled ? "On" : "Off"),
            onEdit: edit("enabled"),
          },
          {
            label: "Reason",
            help: "Shown to the phone in the 380 (Alternative Service) answer.",
            value: e?.reason,
            onEdit: edit("reason"),
          },
          {
            label: "Registration Lifetime",
            help: "The longest an emergency registration lasts.",
            value: e && `${e.registration_expires} s`,
            onEdit: edit("registration_expires"),
          },
        ]}
      />

      <SectionHeader
        id="emergency-numbers-title"
        title={e ? `Numbers (${e.numbers.length})` : "Numbers"}
        description="The numbers dialled for emergency services."
      >
        {editable && e && (
          <Button
            variant="contained"
            color="success"
            size="small"
            onClick={() => setNumberDialog({})}
          >
            Create Number
          </Button>
        )}
      </SectionHeader>
      {emergency.isPending && <Skeleton variant="rounded" height={120} />}
      {e && (
        <DataGrid<EmergencyNumber>
          aria-labelledby="emergency-numbers-title"
          rows={e.numbers}
          getRowId={(row) => row.number}
          columns={editableOnly(numberColumns)}
          localeText={{ noRowsLabel: "No numbers." }}
          {...grid}
        />
      )}

      <SectionHeader
        id="emergency-urns-title"
        title={e ? `Service URNs (${e.service_urns.length})` : "Service URNs"}
        description="The emergency service URNs phones call. A URN not listed falls back to its parent."
      >
        {editable && e && (
          <Button
            variant="contained"
            color="success"
            size="small"
            onClick={() => setCreatingURN(true)}
          >
            Create Service URN
          </Button>
        )}
      </SectionHeader>
      {emergency.isPending && <Skeleton variant="rounded" height={120} />}
      {e && (
        <DataGrid<{ id: string }>
          aria-labelledby="emergency-urns-title"
          rows={e.service_urns.map((id) => ({ id }))}
          columns={editableOnly(urnColumns)}
          {...grid}
        />
      )}

      {setting && e && (
        <EmergencySettingDialog
          emergency={e}
          setting={setting}
          onClose={() => setSetting(null)}
        />
      )}
      {numberDialog && e && (
        <EmergencyNumberDialog
          emergency={e}
          number={numberDialog.number}
          onClose={() => setNumberDialog(null)}
        />
      )}
      {creatingURN && e && (
        <EmergencyURNDialog
          emergency={e}
          onClose={() => setCreatingURN(false)}
        />
      )}
      {deleting && (
        <ConfirmDialog
          title="Delete"
          description={`Delete ${deletionName(deleting)}?`}
          confirmLabel="Delete"
          pending={deletion.isPending}
          onConfirm={() => deletion.mutate(deleting)}
          onClose={() => setDeleting(null)}
        />
      )}
    </Box>
  );
}
