import { reasonUnless } from "@/utils/permissions";
import DomainName from "@/components/DomainName";
import type { SettingRow } from "@/components/SettingsTable";
import type { DiameterRoute } from "@/queries/diameter";
import { applicationLabels } from "@/utils/labels";

const defaultRealmLabel = (application: DiameterRoute["application"]) =>
  application === "sh" || application === "s6c" ? "HSS realm" : "home domain";

export function realmRow(
  route: DiameterRoute | undefined,
  application: DiameterRoute["application"],
  help: string,
  onEdit: (route: DiameterRoute) => void,
  allowed: boolean,
): SettingRow {
  return {
    label: `${applicationLabels[application]} Realm`,
    help: `${help} Default: the ${defaultRealmLabel(application)}.`,
    value: route && <DomainName name={route.destination_realm} />,
    onEdit: route && allowed ? () => onEdit(route) : undefined,
    editReason: route && reasonUnless(allowed),
  };
}
