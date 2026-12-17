import { useState } from "react";
import { FormControlLabel, Switch, TextField } from "@mui/material";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import EditDialog from "@/components/EditDialog";
import { useSnackbar } from "@/contexts/SnackbarContext";
import { type Operator, updateOperator } from "@/queries/operator";

const NUMBER = /^\+?\d{2,15}$/;

export default function EditEchoDialog({
  operator,
  onClose,
}: {
  operator: Operator;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showSnackbar } = useSnackbar();
  const [enabled, setEnabled] = useState(operator.echo.enabled);
  const [number, setNumber] = useState(operator.echo.number);
  const [touched, setTouched] = useState(false);

  const mutation = useMutation({
    mutationFn: updateOperator,
    onSuccess: (updated) => {
      queryClient.setQueryData(["operator"], updated);
      showSnackbar("Echo test updated successfully.", "success");
      onClose();
    },
  });

  const next = number.trim();
  const valid = (next === "" && !enabled) || NUMBER.test(next);

  return (
    <EditDialog
      title="Edit Echo Test"
      valid={valid}
      pending={mutation.isPending}
      error={mutation.error}
      onSubmit={() =>
        mutation.mutate({ ...operator, echo: { enabled, number: next } })
      }
      onClose={onClose}
    >
      <FormControlLabel
        control={
          <Switch
            checked={enabled}
            onChange={(e) => setEnabled(e.target.checked)}
          />
        }
        label="Enabled"
      />
      <TextField
        label="Number"
        value={number}
        onChange={(e) => {
          setNumber(e.target.value);
          setTouched(true);
        }}
        placeholder="1234"
        error={touched && !valid}
        helperText="2 to 15 digits, optionally after a +, like 1234 or +15550001234."
        required={enabled}
      />
    </EditDialog>
  );
}
