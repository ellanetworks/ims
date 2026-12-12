import { useState } from "react";
import { Delete as DeleteIcon, Edit as EditIcon } from "@mui/icons-material";
import {
  DataGrid,
  type GridColDef,
  type GridPaginationModel,
} from "@mui/x-data-grid";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { reasonUnless } from "@/utils/permissions";
import ActionButton from "@/components/ActionButton";
import IconAction from "@/components/IconAction";
import CellLocationDialog from "@/components/CellLocationDialog";
import ConfirmDialog from "@/components/ConfirmDialog";
import QueryAlert from "@/components/QueryAlert";
import SectionHeader from "@/components/SectionHeader";
import { useAuth } from "@/contexts/AuthContext";
import { errorMessage, useSnackbar } from "@/contexts/SnackbarContext";
import {
  type CellLocation,
  cellName,
  deleteCellLocation,
  listCellLocations,
} from "@/queries/emergency";
import { formatTimestamp } from "@/utils/dates";
import { GRID_SX } from "@/utils/layout";

const civicSummary = (l: CellLocation) => {
  const c = l.civic_address;
  if (!c) return "None";
  const text = [c.HNO, c.RD, c.A3].filter(Boolean).join(" ") || c.country;
  return l.civic_validated_at
    ? `${text} (validated)`
    : `${text} (not validated)`;
};

export function CellLocationsTab() {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const editable = useAuth().can("emergency:update");
  const [dialog, setDialog] = useState<{ location?: CellLocation } | null>(
    null,
  );
  const [deleting, setDeleting] = useState<CellLocation | null>(null);
  const [pagination, setPagination] = useState<GridPaginationModel>({
    page: 0,
    pageSize: 25,
  });

  const locations = useQuery({
    queryKey: ["cell-locations", pagination],
    queryFn: () => listCellLocations(pagination.page + 1, pagination.pageSize),
    placeholderData: (prev) => prev,
  });
  const { data, isFetching } = locations;

  const deletion = useMutation({
    mutationFn: (l: CellLocation) => deleteCellLocation(l.id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["cell-locations"] });
      setDeleting(null);
      showSnackbar("Location deleted successfully.", "success");
    },
    onError: (error) => {
      setDeleting(null);
      showSnackbar(`Failed to delete: ${errorMessage(error)}`, "error");
    },
  });

  const columns: GridColDef<CellLocation>[] = [
    {
      field: "covers",
      headerName: "Cell",
      flex: 1,
      minWidth: 220,
      valueGetter: (_value, row) => cellName(row.cell),
    },
    {
      field: "position",
      headerName: "Position",
      flex: 0.8,
      minWidth: 180,
      valueGetter: (_value, row) =>
        `${row.latitude}, ${row.longitude} ± ${row.radius_m} m`,
    },
    {
      field: "civic_address",
      headerName: "Civic Address",
      flex: 1,
      minWidth: 200,
      valueGetter: (_value, row) => civicSummary(row),
    },
    {
      field: "updated_at",
      headerName: "Updated",
      flex: 0.6,
      minWidth: 160,
      valueGetter: (_value, row) => formatTimestamp(row.updated_at),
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
            label={`Edit location of cell ${cellName(row.cell)}`}
            onClick={() => setDialog({ location: row })}
          >
            <EditIcon fontSize="small" color="primary" />
          </IconAction>
          <IconAction
            reason={reasonUnless(editable)}
            size="small"
            label={`Delete location of cell ${cellName(row.cell)}`}
            onClick={() => setDeleting(row)}
          >
            <DeleteIcon fontSize="small" color="primary" />
          </IconAction>
        </>
      ),
    },
  ];

  return (
    <>
      <SectionHeader
        id="cell-locations-title"
        title={data ? `Cell Locations (${data.total_count})` : "Cell Locations"}
        description="Where each cell is. Emergency calls send it to the PSAP as the caller's network location."
        first
      >
        <ActionButton
          reason={reasonUnless(editable)}
          variant="contained"
          color="success"
          size="small"
          onClick={() => setDialog({})}
        >
          Create Location
        </ActionButton>
      </SectionHeader>
      <QueryAlert query={locations} subject="Cell locations" />
      <DataGrid<CellLocation>
        aria-labelledby="cell-locations-title"
        rows={data?.items ?? []}
        columns={columns}
        loading={isFetching && !data}
        paginationMode="server"
        rowCount={data?.total_count ?? 0}
        paginationModel={pagination}
        onPaginationModelChange={setPagination}
        pageSizeOptions={[25, 50, 100]}
        localeText={{ noRowsLabel: "No cell locations." }}
        disableColumnSorting
        disableColumnFilter
        disableColumnMenu
        disableRowSelectionOnClick
        disableVirtualization
        autoHeight
        sx={GRID_SX}
      />
      {dialog && (
        <CellLocationDialog
          location={dialog.location}
          onClose={() => setDialog(null)}
        />
      )}
      {deleting && (
        <ConfirmDialog
          title="Delete"
          description={`Delete the location of cell ${cellName(deleting.cell)}?`}
          confirmLabel="Delete"
          pending={deletion.isPending}
          onConfirm={() => deletion.mutate(deleting)}
          onClose={() => setDeleting(null)}
        />
      )}
    </>
  );
}
