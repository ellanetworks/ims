import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import Dashboard, { formatBytes } from "@/pages/Dashboard";
import type { CallRecordCounts } from "@/queries/callRecords";
import type { ClusterHealth } from "@/queries/cluster";
import type { DiameterPeer } from "@/queries/diameter";
import { identity, operator, page, peer, sip } from "@/test/fixtures";
import { mcpttStatus } from "@/test/mcptt";
import { json, renderWithClient, stubApi } from "@/test/render";

const METRICS = `# HELP ellaims_registered_subscribers Subscribers registered now.
# TYPE ellaims_registered_subscribers gauge
ellaims_registered_subscribers 1234
ellaims_active_calls 7
ellaims_database_storage_bytes{file="main"} 1048576
ellaims_database_storage_bytes{file="wal"} 524288
process_resident_memory_bytes 6.7108864e+07
process_start_time_seconds 1.7e+09
ellaims_trunk_active_calls{trunk="telnyx"} 2
ellaims_trunk_active_calls{trunk="twilio"} 1
`;

const ALERT_COLOR = "rgb(211, 47, 47)";

const WARNING_COLOR = "rgb(237, 108, 2)";

const TRUNKS = [
  {
    id: "0199a4d2-7c1e-7b3a-9f00-000000000001",
    name: "Telnyx",
    status: { state: "up" },
  },
  {
    id: "0199a4d2-7c1e-7b3a-9f00-000000000002",
    name: "Twilio",
    status: { state: "down" },
  },
];

const counts: CallRecordCounts = {
  answered: 60,
  cancelled: 10,
  busy: 20,
  rejected: 0,
  no_answer: 5,
  unavailable: 0,
  failed: 5,
};

const smsc = peer({
  id: "0199a1b2-0000-7000-8000-000000000002",
  host: "smsc.node.epc.mnc001.mcc001.3gppnetwork.org",
  address: "192.0.2.7",
  applications: ["sgd"],
  status: { state: "down", error: "connection refused" },
});

interface Setup {
  peers?: DiameterPeer[];
  number?: string;
  mcptt?: boolean;
  counts?: CallRecordCounts;
  metrics?: () => Response;
  trunks?: unknown[];
  health?: ClusterHealth;
  emergency?: boolean;
  emergencyRoutes?: {
    id: string;
    name: string;
    cell: null;
    trunks: string[];
  }[];
}

const serve = ({
  peers = [peer(), smsc],
  number = "15550000100",
  mcptt = true,
  counts: byOutcome = counts,
  metrics = () => new Response(METRICS, { status: 200 }),
  trunks = TRUNKS,
  health = {
    state: "healthy",
    total_voters: 3,
    healthy_voters: 3,
    failure_tolerance: 1,
  },
  emergency = true,
  emergencyRoutes = [
    {
      id: "e",
      name: "Default",
      cell: null,
      trunks: [TRUNKS[0].id, TRUNKS[1].id],
    },
  ],
}: Setup = {}) => {
  const urls: URL[] = [];
  const track =
    (handler: (url: URL) => Response) =>
    (url: URL): Response => {
      urls.push(url);
      return handler(url);
    };
  vi.stubGlobal(
    "fetch",
    vi.fn(
      stubApi({
        "/api/v1/status": () => json(200, { result: { version: "v0.0.1" } }),
        "/api/v1/operator": () => json(200, { result: operator }),
        "/api/v1/sip": () => json(200, { result: sip }),
        "/api/v1/diameter": () => json(200, { result: identity }),
        "/api/v1/diameter/peers": () => json(200, { result: { items: peers } }),
        "/api/v1/ip-sm-gw/routes": () =>
          json(200, {
            result: {
              items: peers.some((p) => p.id === smsc.id)
                ? [{ id: "r", service_centre: "", peers: [smsc.id] }]
                : [],
            },
          }),
        "/api/v1/ip-sm-gw": () =>
          json(200, {
            result: {
              number,
              name: "sip:ipsmgw.ims.mnc001.mcc001.3gppnetwork.org",
            },
          }),
        "/api/v1/mcptt": () =>
          mcptt
            ? json(200, { result: mcpttStatus })
            : json(404, { error: "MCPTT is not enabled" }),
        "/api/v1/mcptt/registrations": track(() =>
          json(200, { result: page([{}], { per_page: 1, total_count: 12 }) }),
        ),
        "/api/v1/mcptt/calls": track(() =>
          json(200, { result: page([{}], { per_page: 1, total_count: 2 }) }),
        ),
        "/api/v1/metrics": metrics,
        "/api/v1/sip-trunks": () => json(200, { result: { items: trunks } }),
        "/api/v1/cluster/health": () => json(200, { result: health }),
        "/api/v1/emergency": () =>
          json(200, {
            result: {
              enabled: emergency,
              reason: "Use a mobile network",
              service_urns: ["urn:service:sos"],
              numbers: [],
            },
          }),
        "/api/v1/emergency-routes": () =>
          json(200, { result: { items: emergencyRoutes } }),
        "/api/v1/call-records": track((url) =>
          json(200, {
            result: page([{}], {
              per_page: 1,
              total_count: url.searchParams.get("outcome") === "failed" ? 1 : 4,
            }),
          }),
        ),
        "/api/v1/call-records/counts": track(() =>
          json(200, { result: byOutcome }),
        ),
      }),
    ),
  );
  return urls;
};

function Location() {
  const location = useLocation();
  return (
    <div data-testid="location">{location.pathname + location.search}</div>
  );
}

const renderDashboard = () =>
  renderWithClient(
    <MemoryRouter initialEntries={["/dashboard"]}>
      <Routes>
        <Route path="/dashboard" element={<Dashboard />} />
        <Route path="*" element={<Location />} />
      </Routes>
    </MemoryRouter>,
  );

const panel = (name: string) =>
  screen
    .getByRole("heading", { level: 3, name })
    .closest(".MuiCard-root") as HTMLElement;

const findPanel = async (name: string) => {
  await screen.findByRole("heading", { level: 3, name });
  return panel(name);
};

const colorOf = (element: HTMLElement) => getComputedStyle(element).color;

const systemValue = async (label: string) => {
  const system = await screen.findByRole("region", { name: "System" });
  const dt = await within(system).findByText(label, { selector: "dt" });
  return dt.nextElementSibling?.textContent;
};

const outcomes = async () => {
  const list = await screen.findByRole("list", {
    name: "Calls in the last 24 hours",
  });
  return within(list)
    .getAllByRole("link")
    .map((link) => link.getAttribute("aria-label"));
};

const stat = (label: string) =>
  within(panel("Now")).getByText(label).parentElement as HTMLElement;

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("Dashboard", () => {
  it("shows this IMS and its Diameter peers", async () => {
    serve();
    renderDashboard();

    expect(
      await screen.findByRole("heading", { level: 1, name: "Dashboard" }),
    ).toBeInTheDocument();
    expect(document.title).toBe("Dashboard · Ella IMS");

    expect(await systemValue("Operator ID")).toBe("001 / 01");
    expect(await systemValue("Home Domain")).toBe(
      "ims.mnc001.mcc001.3gppnetwork.org",
    );
    expect(await systemValue("P-CSCF Addresses")).toBe(
      "192.0.2.202001:db8::20",
    );

    const peerCard = await findPanel("Diameter Peers");
    const peerCount = await within(peerCard).findByText("1/2");
    expect(colorOf(peerCount)).toBe(WARNING_COLOR);
    expect(peerCard).toHaveTextContent("Open · HSS open");
    expect(peerCard.closest("a")).toHaveAttribute("href", "/cores");
  });

  it("alerts when the HSS is down", async () => {
    serve({
      peers: [
        peer({ status: { state: "down", error: "connection refused" } }),
        { ...smsc, status: { state: "open" } },
      ],
    });
    renderDashboard();

    const peerCard = await findPanel("Diameter Peers");
    const peerCount = await within(peerCard).findByText("1/2");
    expect(colorOf(peerCount)).toBe(ALERT_COLOR);
    expect(peerCard).toHaveTextContent("Open · HSS down");
  });

  it("shows the SIP trunks that are up", async () => {
    serve();
    renderDashboard();

    const trunkCard = await findPanel("SIP Trunks");
    const trunkCount = await within(trunkCard).findByText("1/2");
    expect(colorOf(trunkCount)).toBe(WARNING_COLOR);
    expect(trunkCard.closest("a")).toHaveAttribute("href", "/sip-trunks");

    fireEvent.click(trunkCount);
    expect(await screen.findByTestId("location")).toHaveTextContent(
      "/sip-trunks",
    );
  });

  it("shows the counts without alert when none are down", async () => {
    serve({
      peers: [peer()],
      trunks: [TRUNKS[0], { ...TRUNKS[1], status: { state: "unknown" } }],
    });
    renderDashboard();

    const trunkCount = await within(await findPanel("SIP Trunks")).findByText(
      "1/2",
    );
    expect(colorOf(trunkCount)).not.toBe(WARNING_COLOR);
    expect(colorOf(trunkCount)).not.toBe(ALERT_COLOR);
    const peerCount = await within(panel("Diameter Peers")).findByText("1/1");
    expect(colorOf(peerCount)).not.toBe(WARNING_COLOR);
    expect(colorOf(peerCount)).not.toBe(ALERT_COLOR);
  });

  it("counts the active trunk calls", async () => {
    serve();
    renderDashboard();

    await within(await findPanel("Now")).findByText("1,234");
    expect(stat("Trunk Calls")).toHaveTextContent("3");
  });

  it("shows no SIP trunks and no trunk calls without trunks", async () => {
    serve({ trunks: [] });
    renderDashboard();

    await within(await findPanel("Now")).findByText("1,234");
    await within(panel("SIP Trunks")).findByText("None");
    expect(
      within(panel("Now")).queryByText("Trunk Calls"),
    ).not.toBeInTheDocument();
  });

  it("counts no Diameter peers", async () => {
    serve({ peers: [] });
    renderDashboard();

    const peerCount = await within(
      await findPanel("Diameter Peers"),
    ).findByText("None");
    expect(colorOf(peerCount)).not.toBe(ALERT_COLOR);
  });

  it("shows traffic and system figures from the metrics", async () => {
    serve();
    renderDashboard();

    await within(await findPanel("Now")).findByText("1,234");
    expect(stat("Registered")).toHaveTextContent("1,234");
    expect(stat("Active Calls")).toHaveTextContent("7");

    expect(await systemValue("Process Memory")).toBe("64 MiB");
    expect(await systemValue("Database Size")).toBe("1.5 MiB");
    expect(await systemValue("Uptime")).toMatch(/^\d+ d \d+ h$/);
    expect(await systemValue("Version")).toBe("v0.0.1");
  });

  it("shows N/A for a metric the IMS does not expose", async () => {
    serve({ metrics: () => new Response("", { status: 200 }) });
    renderDashboard();

    await within(await findPanel("Now")).findAllByText("N/A");
    expect(stat("Registered")).toHaveTextContent("N/A");
    expect(stat("Active Calls")).toHaveTextContent("N/A");
  });

  it("says when the metrics fail to load", async () => {
    serve({ metrics: () => new Response("boom", { status: 500 }) });
    renderDashboard();

    const now = await findPanel("Now");
    expect(
      await within(now).findByText("Failed to load data."),
    ).toBeInTheDocument();
    expect(await systemValue("Operator ID")).toBe("001 / 01");
  });

  it("counts the calls of the last 24 hours by outcome", async () => {
    const urls = serve();
    const before = Date.now();
    renderDashboard();

    expect(await outcomes()).toEqual([
      "Answered: 60 (60%)",
      "Not Answered: 35 (35%)",
      "Unreachable: 0 (0%)",
      "Failed: 5 (5%)",
    ]);
    expect(panel("Last 24 Hours")).toHaveTextContent("100 calls");
    expect(panel("Last 24 Hours")).toHaveTextContent("60% answered");

    const request = urls.find(
      (u) => u.pathname === "/api/v1/call-records/counts",
    );
    const start = Date.parse(request?.searchParams.get("start") ?? "");
    expect(before - start).toBeGreaterThanOrEqual(24 * 60 * 60 * 1000 - 1000);
    expect(before - start).toBeLessThanOrEqual(24 * 60 * 60 * 1000 + 1000);
    expect(request?.searchParams.has("end")).toBe(false);

    expect(
      within(panel("Last 24 Hours")).getByRole("link", {
        name: "Last 24 Hours",
      }),
    ).toHaveAttribute("href", "/calls?range=24h");
    expect(
      screen.getByRole("link", { name: "Not Answered: 35 (35%)" }),
    ).toHaveAttribute(
      "href",
      "/calls?outcome=no_answer,busy,cancelled,rejected&range=24h",
    );
  });

  it("says when there were no calls in the last 24 hours", async () => {
    serve({
      counts: {
        answered: 0,
        cancelled: 0,
        busy: 0,
        rejected: 0,
        no_answer: 0,
        unavailable: 0,
        failed: 0,
      },
    });
    renderDashboard();

    await outcomes();
    expect(panel("Last 24 Hours")).toHaveTextContent("No calls");
    expect(panel("Last 24 Hours")).toHaveTextContent("0 calls");
  });

  it("shows every outcome group, even without calls", async () => {
    serve({ counts: { ...counts, answered: 0, failed: 0, busy: 3 } });
    renderDashboard();

    expect(await outcomes()).toEqual([
      "Answered: 0 (0%)",
      "Not Answered: 18 (100%)",
      "Unreachable: 0 (0%)",
      "Failed: 0 (0%)",
    ]);
  });

  it("opens the calls of an outcome when it is clicked", async () => {
    serve();
    renderDashboard();

    await outcomes();
    fireEvent.click(screen.getByRole("link", { name: "Answered: 60 (60%)" }));

    expect(await screen.findByTestId("location")).toHaveTextContent(
      "/calls?outcome=answered&range=24h",
    );
  });

  it("shows the services that are enabled", async () => {
    const urls = serve();
    renderDashboard();

    const sms = await findPanel("SMS over IP");
    expect(await within(sms).findByText("Enabled")).toBeInTheDocument();
    expect(within(sms).getByText("15550000100")).toBeInTheDocument();
    expect(sms).toHaveTextContent(
      "smsc.node.epc.mnc001.mcc001.3gppnetwork.org",
    );
    expect(within(sms).getByText("down")).toBeInTheDocument();

    const ptt = await findPanel("Push-to-Talk");
    expect(await within(ptt).findByText("Enabled")).toBeInTheDocument();
    expect(await within(ptt).findByText("12")).toBeInTheDocument();
    expect(within(ptt).getByText("2")).toBeInTheDocument();
    expect(
      within(ptt).getByRole("link", { name: "Push-to-Talk" }),
    ).toHaveAttribute("href", "/ptt");
    expect(
      urls
        .filter((u) => u.pathname.startsWith("/api/v1/mcptt/"))
        .every((u) => u.searchParams.get("per_page") === "1"),
    ).toBe(true);
  });

  it("shows the services that are disabled", async () => {
    const urls = serve({
      number: "",
      mcptt: false,
    });
    renderDashboard();

    const sms = await findPanel("SMS over IP");
    expect(await within(sms).findByText("Disabled")).toBeInTheDocument();
    expect(within(sms).queryByText("IP-SM-GW Number")).not.toBeInTheDocument();

    const ptt = await findPanel("Push-to-Talk");
    expect(await within(ptt).findByText("Disabled")).toBeInTheDocument();
    expect(
      within(ptt).queryByText("Registered Clients"),
    ).not.toBeInTheDocument();
    expect(urls.some((u) => u.pathname.startsWith("/api/v1/mcptt/"))).toBe(
      false,
    );
  });

  it("shows the healthy voters of the cluster", async () => {
    serve();
    renderDashboard();

    const card = await findPanel("High Availability");
    const ratio = await within(card).findByText("3/3");
    expect(colorOf(ratio)).not.toBe(ALERT_COLOR);
    expect(card.closest("a")).toHaveAttribute("href", "/cluster");
  });

  it("alerts when a voter is unhealthy", async () => {
    serve({
      health: {
        state: "degraded",
        total_voters: 3,
        healthy_voters: 2,
        failure_tolerance: 0,
      },
    });
    renderDashboard();

    const card = await findPanel("High Availability");
    expect(colorOf(await within(card).findByText("2/3"))).toBe(ALERT_COLOR);
  });

  it.each([
    ["no_leader", "No leader"],
    ["unknown", "Unknown"],
  ] as const)("shows %s cluster health", async (state, label) => {
    serve({ health: { state, total_voters: 3 } });
    renderDashboard();

    const card = await findPanel("High Availability");
    expect(await within(card).findByText(label)).toBeInTheDocument();
  });

  it("shows the emergency route trunks and the emergency calls of the last 24 hours", async () => {
    const urls = serve();
    renderDashboard();

    const card = await findPanel("Emergency Calls");
    expect(await within(card).findByText("Enabled")).toBeInTheDocument();
    expect(colorOf(await within(card).findByText("1/2"))).toBe(WARNING_COLOR);
    expect(within(card).getByText("4")).toBeVisible();
    expect(colorOf(within(card).getByText("1"))).toBe(ALERT_COLOR);
    expect(
      within(card).getByRole("link", { name: "Emergency Calls" }),
    ).toHaveAttribute("href", "/emergency");

    const requests = urls.filter((u) => u.pathname === "/api/v1/call-records");
    expect(requests).toHaveLength(2);
    expect(
      requests.every(
        (u) =>
          u.searchParams.get("emergency") === "true" &&
          u.searchParams.get("per_page") === "1" &&
          u.searchParams.has("start"),
      ),
    ).toBe(true);
  });

  it("alerts when no emergency route has a trunk", async () => {
    serve({ emergencyRoutes: [] });
    renderDashboard();

    const card = await findPanel("Emergency Calls");
    expect(colorOf(await within(card).findByText("No route"))).toBe(
      ALERT_COLOR,
    );
  });

  it("shows emergency calls as disabled", async () => {
    const urls = serve({ emergency: false });
    renderDashboard();

    const card = await findPanel("Emergency Calls");
    expect(await within(card).findByText("Disabled")).toBeInTheDocument();
    expect(within(card).queryByText("Route Trunks Up")).not.toBeInTheDocument();
    expect(urls.some((u) => u.pathname === "/api/v1/call-records")).toBe(false);
  });

  it("warns when SMS over IP has no SMSC peer", async () => {
    serve({ peers: [peer()] });
    renderDashboard();

    const sms = await findPanel("SMS over IP");
    expect(await within(sms).findByText("no SMSC peer")).toBeInTheDocument();
  });
});

describe("formatBytes", () => {
  it.each([
    [0, "0 B"],
    [1023, "1,023 B"],
    [1536, "1.5 KiB"],
    [64 * 1024 * 1024, "64 MiB"],
    [3 * 1024 ** 5, "3,072 TiB"],
  ])("formats %d as %s", (bytes, want) => {
    expect(formatBytes(bytes)).toBe(want);
  });
});
