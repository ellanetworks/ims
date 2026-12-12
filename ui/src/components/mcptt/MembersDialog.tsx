import { useState } from "react";
import {
  Autocomplete,
  Button,
  Stack,
  Switch,
  TextField,
  Tooltip,
  Typography,
} from "@mui/material";
import { Add as AddIcon, Delete as DeleteIcon } from "@mui/icons-material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import DetailTable from "@/components/DetailTable";
import EditDialog from "@/components/EditDialog";
import IconAction from "@/components/IconAction";
import { useSnackbar } from "@/contexts/SnackbarContext";
import {
  deleteMember,
  type Group,
  type Member,
  mcpttKeys,
  type MCPTTUser,
  putMember,
} from "@/queries/mcptt";
import { groupLabel, sameIdentity, userLabel } from "@/utils/mcptt";

const TALK_HELP =
  "On: the member can talk in the group's calls. Off: the member only listens.";
const AFFILIATED_HELP =
  "On: the member's phones join the group's calls as soon as they are signed in. Off: the member chooses the group on the phone first.";

interface Row extends Member {
  added: boolean;
  removed: boolean;
}

const same = (a: Member, b: Member) =>
  a.recvonly === b.recvonly &&
  (a.implicit_affiliation ?? false) === (b.implicit_affiliation ?? false);

export default function MembersDialog({
  group,
  users,
  domain,
  onClose,
}: {
  group: Group;
  users: MCPTTUser[];
  domain: string;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [rows, setRows] = useState<Row[]>(() =>
    group.members.map((m) => ({ ...m, added: false, removed: false })),
  );
  const [candidate, setCandidate] = useState<string | null>(null);

  const nameOf = (id: string) => {
    const u = users.find((x) => sameIdentity(x.mcptt_id, id));
    return u ? userLabel(u, domain) : id;
  };
  const label = groupLabel(group, domain);

  const removals = rows.filter((r) => r.removed && !r.added);
  const updates = rows.filter((r) => {
    if (r.removed) return false;
    if (r.added) return true;
    const before = group.members.find((m) =>
      sameIdentity(m.mcptt_id, r.mcptt_id),
    );
    return !before || !same(before, r);
  });
  const candidates = users.filter(
    (u) =>
      !rows.some((r) => !r.removed && sameIdentity(r.mcptt_id, u.mcptt_id)),
  );

  const save = useMutation({
    mutationFn: async () => {
      for (const r of removals) await deleteMember(group.group_id, r.mcptt_id);
      for (const r of updates)
        await putMember(group.group_id, {
          mcptt_id: r.mcptt_id,
          recvonly: r.recvonly,
          implicit_affiliation: r.implicit_affiliation ?? false,
        });
    },
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: mcpttKeys.groups });
      void queryClient.invalidateQueries({ queryKey: mcpttKeys.users });
      void queryClient.invalidateQueries({ queryKey: mcpttKeys.affiliations });
    },
    onSuccess: () => {
      showSnackbar("Members saved successfully.", "success");
      onClose();
    },
  });

  const change = (id: string, patch: Partial<Row>) =>
    setRows((current) =>
      current.map((r) => (r.mcptt_id === id ? { ...r, ...patch } : r)),
    );

  const add = () => {
    if (!candidate) return;
    if (rows.some((r) => r.mcptt_id === candidate)) {
      change(candidate, { removed: false });
    } else {
      setRows((current) => [
        ...current,
        {
          mcptt_id: candidate,
          recvonly: false,
          implicit_affiliation: true,
          added: true,
          removed: false,
        },
      ]);
    }
    setCandidate(null);
  };

  const remove = (r: Row) =>
    r.added
      ? setRows((current) => current.filter((x) => x.mcptt_id !== r.mcptt_id))
      : change(r.mcptt_id, { removed: true });

  const kept = rows.filter((r) => !r.removed).length;

  return (
    <EditDialog
      title={`Members of ${label} (${kept})`}
      submitLabel="Save"
      pendingLabel="Saving…"
      failure="Could not save the members"
      valid={removals.length + updates.length > 0}
      pending={save.isPending}
      error={save.error}
      onSubmit={() => save.mutate()}
      onClose={onClose}
      maxWidth="md"
      minHeight={420}
    >
      <Typography variant="body2" color="text.secondary">
        Members can call the group and hear its calls. Nothing changes until you
        save.
      </Typography>
      <Stack direction="row" spacing={1} sx={{ alignItems: "center" }}>
        <Autocomplete
          size="small"
          sx={{ flex: 1 }}
          options={candidates.map((u) => u.mcptt_id)}
          value={candidate}
          onChange={(_e, v) => setCandidate(v)}
          getOptionLabel={nameOf}
          noOptionsText="Every user is a member already."
          renderInput={(params) => <TextField {...params} label="User" />}
        />
        <Button
          variant="outlined"
          startIcon={<AddIcon />}
          disabled={!candidate}
          onClick={add}
        >
          Add
        </Button>
      </Stack>
      <DetailTable
        label="Members"
        rows={rows.filter((r) => !r.removed)}
        rowKey={(r) => r.mcptt_id}
        empty="No members yet."
        columns={[
          {
            header: "Member",
            cell: (r) => `${nameOf(r.mcptt_id)}${r.added ? " (new)" : ""}`,
          },
          {
            header: "Can Talk",
            cell: (r) => (
              <Tooltip title={TALK_HELP} arrow>
                <Switch
                  size="small"
                  checked={!r.recvonly}
                  onChange={(e) =>
                    change(r.mcptt_id, { recvonly: !e.target.checked })
                  }
                  slotProps={{
                    input: { "aria-label": `${nameOf(r.mcptt_id)} can talk` },
                  }}
                />
              </Tooltip>
            ),
          },
          {
            header: "Always Affiliated",
            cell: (r) => (
              <Tooltip title={AFFILIATED_HELP} arrow>
                <Switch
                  size="small"
                  checked={r.implicit_affiliation ?? false}
                  onChange={(e) =>
                    change(r.mcptt_id, {
                      implicit_affiliation: e.target.checked,
                    })
                  }
                  slotProps={{
                    input: {
                      "aria-label": `${nameOf(r.mcptt_id)} always affiliated`,
                    },
                  }}
                />
              </Tooltip>
            ),
          },
          {
            header: "Actions",
            align: "right",
            cell: (r) => (
              <IconAction
                size="small"
                label={`Remove ${nameOf(r.mcptt_id)}`}
                onClick={() => remove(r)}
              >
                <DeleteIcon fontSize="small" color="primary" />
              </IconAction>
            ),
          },
        ]}
      />
    </EditDialog>
  );
}
