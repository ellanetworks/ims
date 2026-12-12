import { useState } from "react";
import { Box, Skeleton, Tab, Tabs } from "@mui/material";
import ActionButton from "@/components/ActionButton";
import { reasonUnless } from "@/utils/permissions";
import { Delete as DeleteIcon, Edit as EditIcon } from "@mui/icons-material";
import { DataGrid, type GridColDef } from "@mui/x-data-grid";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, Navigate, useParams } from "react-router-dom";
import IconAction from "@/components/IconAction";
import ConfirmDialog from "@/components/ConfirmDialog";
import {
  EmergencyNumberDialog,
  type EmergencySetting,
  EmergencySettingDialog,
  EmergencyURNDialog,
  ProviderDialog,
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
import { CellLocationsTab } from "@/pages/emergency/CellLocations";
import { RoutesTab } from "@/pages/emergency/Routes";
import { GRID_SX } from "@/utils/layout";

export const TABS = ["settings", "routes", "cell-locations"] as const;

type TabName = (typeof TABS)[number];

type Deletion =
  { kind: "number"; number: EmergencyNumber } | { kind: "urn"; urn: string };

const without = (e: EmergencySettings, d: Deletion): EmergencySettings =>
  d.kind === "number"
    ? { ...e, numbers: e.numbers.filter((n) => n.number !== d.number.number) }
    : { ...e, service_urns: e.service_urns.filter((u) => u !== d.urn) };

const deletionName = (d: Deletion) =>
  d.kind === "number" ? `number ${d.number.number}` : `service URN ${d.urn}`;

export default function Emergency() {
  const { tab } = useParams();

  if (!TABS.includes(tab as TabName)) {
    return <Navigate to="/emergency/settings" replace />;
  }

  return (
    <Box component="section" aria-labelledby="emergency-title">
      <PageHeader
        id="emergency-title"
        title="Emergency Calls"
        description="Which calls are emergency calls, and where the IMS sends them."
      />
      <Box sx={{ borderBottom: 1, borderColor: "divider", mb: 3 }}>
        <Tabs value={tab} aria-label="Emergency calls">
          <Tab
            value="settings"
            label="Settings"
            component={Link}
            to="/emergency/settings"
          />
          <Tab
            value="routes"
            label="Routes"
            component={Link}
            to="/emergency/routes"
          />
          <Tab
            value="cell-locations"
            label="Cell Locations"
            component={Link}
            to="/emergency/cell-locations"
          />
        </Tabs>
      </Box>
      <Box role="tabpanel" aria-label={tab}>
        {tab === "settings" && <SettingsTab />}
        {tab === "routes" && <RoutesTab />}
        {tab === "cell-locations" && <CellLocationsTab />}
      </Box>
    </Box>
  );
}

function SettingsTab() {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const editable = useAuth().can("emergency:update");
  const [setting, setSetting] = useState<EmergencySetting | null>(null);
  const [numberDialog, setNumberDialog] = useState<{
    number?: EmergencyNumber;
  } | null>(null);
  const [creatingURN, setCreatingURN] = useState(false);
  const [editingProvider, setEditingProvider] = useState(false);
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
    e && editable
      ? { onEdit: () => setSetting(s) }
      : { editReason: e && reasonUnless(editable) };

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
          <IconAction
            reason={reasonUnless(editable)}
            size="small"
            label={`Edit number ${row.number}`}
            onClick={() => setNumberDialog({ number: row })}
          >
            <EditIcon fontSize="small" color="primary" />
          </IconAction>
          <IconAction
            reason={reasonUnless(editable)}
            size="small"
            label={`Delete number ${row.number}`}
            onClick={() => setDeleting({ kind: "number", number: row })}
          >
            <DeleteIcon fontSize="small" color="primary" />
          </IconAction>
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
          <IconAction
            reason={reasonUnless(editable)}
            size="small"
            label={`Delete service URN ${row.id}`}
            onClick={() => setDeleting({ kind: "urn", urn: row.id })}
          >
            <DeleteIcon fontSize="small" color="primary" />
          </IconAction>
        ),
    },
  ];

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
    <>
      <SectionHeader
        id="emergency-settings-title"
        title="Settings"
        description="How the IMS answers emergency calls and emergency registrations."
        first
      />
      <QueryAlert query={emergency} subject="Emergency settings" />
      <SettingsTable
        label="Emergency settings"
        loading={emergency.isPending}
        rows={[
          {
            label: "Emergency Calls",
            help: "When off, emergency calls get a 380 (Alternative Service) and emergency registrations are refused.",
            value: e && (e.enabled ? "On" : "Off"),
            ...edit("enabled"),
          },
          {
            label: "Reason",
            help: "Shown to the phone in the 380 (Alternative Service) answer.",
            value: e?.reason,
            ...edit("reason"),
          },
          {
            label: "Provider",
            help: "You, as the PSAP sees you: your name and your 24/7 support line.",
            value:
              e &&
              (e.provider
                ? `${e.provider.name}, ${e.provider.contact}`
                : "Not set"),
            onEdit: e && editable ? () => setEditingProvider(true) : undefined,
            editReason: e && reasonUnless(editable),
          },
        ]}
      />

      <SectionHeader
        id="emergency-numbers-title"
        title={e ? `Numbers (${e.numbers.length})` : "Numbers"}
        description="The numbers dialled for emergency services."
      >
        {e && (
          <ActionButton
            reason={reasonUnless(editable)}
            variant="contained"
            color="success"
            size="small"
            onClick={() => setNumberDialog({})}
          >
            Create Number
          </ActionButton>
        )}
      </SectionHeader>
      {emergency.isPending && <Skeleton variant="rounded" height={120} />}
      {e && (
        <DataGrid<EmergencyNumber>
          aria-labelledby="emergency-numbers-title"
          rows={e.numbers}
          getRowId={(row) => row.number}
          columns={numberColumns}
          localeText={{ noRowsLabel: "No numbers." }}
          {...grid}
        />
      )}

      <SectionHeader
        id="emergency-urns-title"
        title={e ? `Service URNs (${e.service_urns.length})` : "Service URNs"}
        description="The emergency service URNs phones call. A URN not listed falls back to its parent."
      >
        {e && (
          <ActionButton
            reason={reasonUnless(editable)}
            variant="contained"
            color="success"
            size="small"
            onClick={() => setCreatingURN(true)}
          >
            Create Service URN
          </ActionButton>
        )}
      </SectionHeader>
      {emergency.isPending && <Skeleton variant="rounded" height={120} />}
      {e && (
        <DataGrid<{ id: string }>
          aria-labelledby="emergency-urns-title"
          rows={e.service_urns.map((id) => ({ id }))}
          columns={urnColumns}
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
      {editingProvider && e && (
        <ProviderDialog
          emergency={e}
          onClose={() => setEditingProvider(false)}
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
    </>
  );
}
