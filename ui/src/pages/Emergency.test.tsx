import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import type { Auth } from "@/contexts/AuthContext";
import Emergency from "@/pages/Emergency";
import type {
  CellLocation,
  Emergency as EmergencySettings,
  EmergencyRoute,
} from "@/queries/emergency";
import type { SIPTrunk } from "@/queries/sipTrunks";
import {
  adminAuth,
  json,
  readOnlyAuth,
  renderWithClient,
  stubApi,
} from "@/test/render";

const defaults: EmergencySettings = {
  enabled: false,
  reason: "Emergency calls are not supported on this network",
  service_urns: [
    "urn:service:sos",
    "urn:service:sos.fire",
    "urn:service:sos.police",
  ],
  numbers: [
    { number: "112", service_urn: "urn:service:sos", action: "accept" },
    { number: "911", service_urn: "urn:service:sos", action: "accept" },
  ],
};

const psap = {
  id: "0192a000-0000-7000-8000-000000000091",
  name: "PSAP",
  addresses: [{ host: "psap.example.org", transport: "tcp" }],
  trusted: true,
  emergency: true,
  keepalive_interval: 30,
  enabled: true,
  effective: {
    domain: "psap.example.org",
    inbound_cidrs: [],
    tls_identities: [],
  },
  status: { state: "up" },
} as SIPTrunk;

const carrier = {
  ...psap,
  id: "0192a000-0000-7000-8000-000000000092",
  name: "Carrier",
  emergency: false,
} as SIPTrunk;

const defaultRoute: EmergencyRoute = {
  id: "0192a000-0000-7000-8000-000000000093",
  name: "County",
  cell: null,
  trunks: [psap.id],
  request_uri: "number",
  number: "5550100",
};

const office: CellLocation = {
  id: "0192a000-0000-7000-8000-000000000094",
  cell: { rat: "eutra", mcc: "310", mnc: "410", cell_identity: "019C501" },
  latitude: 45.5019,
  longitude: -73.5674,
  radius_m: 40,
  civic_address: {
    country: "CA",
    A3: "Montreal",
    RD: "Rue Sainte-Catherine",
    HNO: "1000",
  },
  civic_validated_at: "2026-11-02T00:00:00Z",
  updated_at: "2026-12-01T09:30:00Z",
};

const renderAt = (tab: string, auth: Auth = adminAuth) =>
  renderWithClient(
    <MemoryRouter initialEntries={[`/emergency/${tab}`]}>
      <Routes>
        <Route path="/emergency/:tab" element={<Emergency />} />
      </Routes>
    </MemoryRouter>,
    auth,
  );

let sent: { method: string; path: string; body: unknown }[] = [];

const serve = (emergency: EmergencySettings = defaults) => {
  const puts: unknown[] = [];
  sent = [];
  const record = (url: URL, init?: RequestInit) => {
    const body =
      init?.body === undefined ? undefined : JSON.parse(String(init.body));
    sent.push({ method: init?.method ?? "GET", path: url.pathname, body });
    return body;
  };

  vi.stubGlobal(
    "fetch",
    vi.fn(
      stubApi({
        "/api/v1/emergency": (_url: URL, init?: RequestInit) => {
          if (init?.method === "PUT") {
            const body = JSON.parse(String(init.body));
            puts.push(body);
            return json(200, { result: body });
          }

          return json(200, { result: emergency });
        },
        "/api/v1/sip-trunks": () =>
          json(200, { result: { items: [psap, carrier] } }),
        "/api/v1/emergency-routes": (url, init) => {
          const body = record(url, init);
          return init?.method === "POST"
            ? json(201, { result: { ...(body as object), id: "new" } })
            : json(200, { result: { items: [defaultRoute] } });
        },
        [`/api/v1/emergency-routes/${defaultRoute.id}`]: (url, init) => {
          record(url, init);
          return json(200, { result: { message: "Emergency route deleted" } });
        },
        "/api/v1/cell-locations": (url, init) => {
          const body = record(url, init);
          return init?.method === "POST"
            ? json(201, { result: { ...(body as object), id: "new" } })
            : json(200, {
                result: {
                  items: [office],
                  page: 1,
                  per_page: 25,
                  total_count: 1,
                },
              });
        },
      }),
    ),
  );

  return puts;
};

const settingRows = () =>
  Array.from(
    screen
      .getByRole("table", { name: "Emergency settings" })
      .querySelectorAll(":scope > tbody > tr"),
  ).map((row) => [
    row.querySelector("td")?.textContent,
    row.querySelector("td")?.nextElementSibling?.textContent,
  ]);

const row = async (text: string) =>
  (await screen.findByText(text)).closest('[role="row"]') as HTMLElement;

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("Emergency", () => {
  it("shows the settings, numbers and service URNs", async () => {
    serve();

    renderAt("settings");

    expect(await row("911")).toHaveTextContent("911urn:service:sosAccept");
    expect(settingRows()).toEqual([
      ["Emergency Calls", "Off"],
      ["Reason", defaults.reason],
      ["Provider", "Not set"],
    ]);
    expect(await row("urn:service:sos.police")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", {
        name: "Delete service URN urn:service:sos",
      }),
    ).not.toBeInTheDocument();
  });

  it("turns emergency calls on", async () => {
    const puts = serve();

    renderAt("settings");

    fireEvent.click(
      await screen.findByRole("button", { name: "Edit Emergency Calls" }),
    );
    fireEvent.click(screen.getByRole("switch", { name: "Emergency calls" }));
    fireEvent.click(screen.getByRole("button", { name: "Update" }));

    await waitFor(() => expect(puts).toEqual([{ ...defaults, enabled: true }]));
    await waitFor(() =>
      expect(settingRows()[0]).toEqual(["Emergency Calls", "On"]),
    );
  });

  it("creates a number", async () => {
    const puts = serve();

    renderAt("settings");

    fireEvent.click(
      await screen.findByRole("button", { name: "Create Number" }),
    );
    const dialog = screen.getByRole("dialog");
    const number = within(dialog).getByRole("textbox", { name: "Number" });

    expect(number).not.toHaveAttribute("aria-invalid", "true");

    fireEvent.change(number, { target: { value: "911" } });
    fireEvent.blur(number);
    expect(
      within(dialog).getByText("Already an emergency number"),
    ).toBeInTheDocument();

    fireEvent.change(number, { target: { value: "999" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(puts).toEqual([
        {
          ...defaults,
          numbers: [
            ...defaults.numbers,
            { number: "999", service_urn: "urn:service:sos", action: "accept" },
          ],
        },
      ]),
    );
  });

  it("deletes a service URN", async () => {
    const puts = serve();

    renderAt("settings");

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Delete service URN urn:service:sos.fire",
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() =>
      expect(puts).toEqual([
        {
          ...defaults,
          service_urns: ["urn:service:sos", "urn:service:sos.police"],
        },
      ]),
    );
  });

  it("is read-only without the update permission", async () => {
    serve();

    renderAt("settings", readOnlyAuth);

    await row("911");
    expect(
      screen.queryByRole("button", { name: /^Create/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /^Edit/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /^Delete/ }),
    ).not.toBeInTheDocument();
  });

  it("sets the provider", async () => {
    const puts = serve();

    renderAt("settings");

    fireEvent.click(
      await screen.findByRole("button", { name: "Edit Provider" }),
    );
    const dialog = screen.getByRole("dialog");
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Name" }), {
      target: { value: "Example Mobile" },
    });
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Contact" }), {
      target: { value: "tel:+15550100" },
    });
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "Languages" }),
      { target: { value: "en, es" } },
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Update" }));

    await waitFor(() =>
      expect(puts).toEqual([
        {
          ...defaults,
          provider: {
            name: "Example Mobile",
            contact: "tel:+15550100",
            languages: ["en", "es"],
            id_series: "",
            id: "",
          },
        },
      ]),
    );
  });

  it("lists the routes and creates one for a cell", async () => {
    serve();

    renderAt("routes");

    expect(await row("County")).toHaveTextContent("CountyDefault5550100PSAP");

    fireEvent.click(
      await screen.findByRole("button", { name: "Create Route" }),
    );
    const dialog = screen.getByRole("dialog");
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Name" }), {
      target: { value: "Office" },
    });
    fireEvent.mouseDown(
      within(dialog).getByRole("combobox", { name: "Covers" }),
    );
    fireEvent.click(screen.getByRole("option", { name: "Cell" }));
    fireEvent.change(within(dialog).getByRole("textbox", { name: "MCC" }), {
      target: { value: "310" },
    });
    fireEvent.change(within(dialog).getByRole("textbox", { name: "MNC" }), {
      target: { value: "410" },
    });
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: "Cell Identity" }),
      { target: { value: "019c501" } },
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Add Trunk" }));
    expect(screen.queryByRole("menuitem", { name: "Carrier" })).toBeNull();
    fireEvent.click(screen.getByRole("menuitem", { name: "PSAP" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(sent.filter((r) => r.method === "POST")).toEqual([
        {
          method: "POST",
          path: "/api/v1/emergency-routes",
          body: {
            name: "Office",
            cell: {
              rat: "eutra",
              mcc: "310",
              mnc: "410",
              cell_identity: "019C501",
            },
            trunks: [psap.id],
            request_uri: "urn",
            number: "",
          },
        },
      ]),
    );
  });

  it("lists the cell locations and creates one", async () => {
    serve();

    renderAt("cell-locations");

    expect(await row("310-410-019C501")).toHaveTextContent(
      "1000 Rue Sainte-Catherine Montreal (validated)",
    );

    fireEvent.click(screen.getByRole("button", { name: "Create Location" }));
    const dialog = screen.getByRole("dialog");
    for (const [name, value] of [
      ["MCC", "310"],
      ["MNC", "410"],
      ["Cell Identity", "019c502"],
      ["Latitude", "45.5"],
      ["Longitude", "-73.6"],
      ["Radius (m)", "250"],
    ]) {
      fireEvent.change(within(dialog).getByRole("textbox", { name }), {
        target: { value },
      });
    }
    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(sent.filter((r) => r.method === "POST")).toEqual([
        {
          method: "POST",
          path: "/api/v1/cell-locations",
          body: {
            cell: {
              rat: "eutra",
              mcc: "310",
              mnc: "410",
              cell_identity: "019C502",
            },
            latitude: 45.5,
            longitude: -73.6,
            radius_m: 250,
            civic_address: null,
            civic_validated_at: null,
          },
        },
      ]),
    );
  });

  it("hides the route and location actions without the update permission", async () => {
    serve();

    renderAt("routes", readOnlyAuth);
    await row("County");
    expect(
      screen.queryByRole("button", { name: /^(Create|Edit|Delete)/ }),
    ).toBeNull();
  });
});
