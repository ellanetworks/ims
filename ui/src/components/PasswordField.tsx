import { useState } from "react";
import { InputAdornment, TextField, type TextFieldProps } from "@mui/material";
import { Visibility, VisibilityOff } from "@mui/icons-material";
import IconAction from "@/components/IconAction";

export default function PasswordField({ slotProps, ...props }: TextFieldProps) {
  const [shown, setShown] = useState(false);

  return (
    <TextField
      {...props}
      type={shown ? "text" : "password"}
      slotProps={{
        ...slotProps,
        input: {
          ...(slotProps?.input as object | undefined),
          endAdornment: (
            <InputAdornment position="end">
              <IconAction
                label={shown ? "Hide password" : "Show password"}
                onClick={() => setShown((s) => !s)}
                edge="end"
              >
                {shown ? <VisibilityOff /> : <Visibility />}
              </IconAction>
            </InputAdornment>
          ),
        },
      }}
    />
  );
}
