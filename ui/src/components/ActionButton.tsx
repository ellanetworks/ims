import type { ElementType } from "react";
import { Button, Tooltip, type ButtonProps } from "@mui/material";

export default function ActionButton<C extends ElementType = "button">({
  reason,
  disabled,
  ...props
}: ButtonProps<C, { component?: C }> & { reason?: string }) {
  return (
    <Tooltip title={reason ?? ""} arrow>
      <span style={{ display: "inline-flex" }}>
        <Button disabled={disabled || reason !== undefined} {...props} />
      </span>
    </Tooltip>
  );
}
