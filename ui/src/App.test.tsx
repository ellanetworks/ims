import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import App from "@/App";
import { RoleID } from "@/queries/users";
import { makeToken } from "@/test/jwt";
import { identity, operator, policy, sip } from "@/test/fixtures";
import { json, renderWithClient, stubApi } from "@/test/render";
import { rememberReturnPath, returnPath } from "@/utils/returnPath";

const serve = (role: RoleID | null = RoleID.Admin, logoutURL?: string) => {
  let session = role;
  vi.stubGlobal(
    "fetch",
    vi.fn(
      stubApi({
        "/api/v1/auth/refresh": () =>
          session === null
            ? json(401, { error: "No valid session" })
            : json(200, {
                result: { token: makeToken("user@example.com", session) },
              }),
        "/api/v1/auth/logout": () => {
          session = null;
          return logoutURL
            ? json(200, { result: { redirect_url: logoutURL } })
            : new Response(null, { status: 204 });
        },
        "/api/v1/status": () =>
          json(200, {
            result: { version: "v0.0.1", revision: "", initialized: true },
          }),
        "/api/v1/operator": () => json(200, { result: operator }),
        "/api/v1/sip": () => json(200, { result: sip }),
        "/api/v1/diameter": () => json(200, { result: identity }),
        "/api/v1/diameter/peers": () => json(200, { result: { items: [] } }),
        "/api/v1/policy": () => json(200, { result: policy() }),
        "/api/v1/registrations": () =>
          json(200, {
            result: { items: [], page: 1, per_page: 25, total_count: 0 },
          }),
      }),
    ),
  );
};

const renderAt = (path: string) =>
  renderWithClient(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  );

afterEach(() => {
  vi.unstubAllGlobals();
  sessionStorage.clear();
});

describe("App", () => {
  it("renders the top bar, the navigation and the footer", async () => {
    serve();
    renderAt("/cores");

    expect(
      await screen.findByRole("img", { name: "Ella IMS Logo" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("banner")).toHaveTextContent("Ella IMS");
    expect(
      await within(screen.getByRole("banner")).findByText("v0.0.1"),
    ).toBeInTheDocument();
    expect(
      within(screen.getByRole("navigation", { name: "Main" }))
        .getAllByRole("link")
        .map((link) => [link.textContent, link.getAttribute("href")]),
    ).toEqual([
      ["Dashboard", "/dashboard"],
      ["Operator", "/operator"],
      ["Cores", "/cores"],
      ["SIP Trunks", "/sip-trunks"],
      ["Registrations", "/registrations"],
      ["Calls", "/calls"],
      ["SMS over IP", "/sms"],
      ["Push-to-Talk", "/ptt"],
      ["Emergency Calls", "/emergency"],
      ["Users", "/users"],
      ["Single Sign-On", "/single-sign-on"],
      ["Cluster", "/cluster"],
    ]);
    expect(screen.getByRole("main")).toBeInTheDocument();
    expect(screen.getByRole("contentinfo")).toBeInTheDocument();

    const docs = screen.getByRole("link", { name: "Documentation" });
    expect(docs).toHaveAttribute("href", "https://docs.ellanetworks.com/ims/");
    expect(docs).toHaveAttribute("target", "_blank");

    const bug = screen.getByRole("link", { name: "Report a bug" });
    expect(bug).toHaveAttribute(
      "href",
      "https://github.com/ellanetworks/ims/issues/new/choose",
    );
    expect(bug).toHaveAttribute("target", "_blank");
  });

  it("opens the Dashboard by default", async () => {
    serve();
    renderAt("/");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Dashboard" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Dashboard" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(document.title).toBe("Dashboard · Ella IMS");
  });

  it("returns to the page asked for before single sign-on", async () => {
    serve();
    rememberReturnPath("/operator");
    renderAt("/");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Operator" }),
    ).toBeInTheDocument();
    expect(returnPath()).toBeUndefined();
  });

  it("opens the home page when the page asked for is not allowed", async () => {
    serve(RoleID.ReadOnly);
    rememberReturnPath("/users");
    renderAt("/");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Dashboard" }),
    ).toBeInTheDocument();
  });

  it("forgets a page asked for long ago", async () => {
    serve();
    sessionStorage.setItem(
      "ims.returnPath",
      JSON.stringify({ path: "/operator", at: Date.now() - 11 * 60_000 }),
    );
    renderAt("/");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Dashboard" }),
    ).toBeInTheDocument();
  });

  it("navigates between pages", async () => {
    serve();
    renderAt("/cores");

    fireEvent.click(await screen.findByRole("link", { name: "Operator" }));
    expect(
      await screen.findByRole("heading", { level: 1, name: "Operator" }),
    ).toBeInTheDocument();
    expect(await screen.findByText("001 / 01")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("link", { name: "Registrations" }));
    expect(
      await screen.findByRole("heading", {
        level: 1,
        name: "Registrations (0)",
      }),
    ).toBeInTheDocument();
  });

  it("goes to the login page without a session", async () => {
    serve(null);
    renderAt("/cores");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Login" }),
    ).toBeInTheDocument();
  });

  it("shows a Read Only user every page but Users, and no edit", async () => {
    serve(RoleID.ReadOnly);
    renderAt("/users");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Dashboard" }),
    ).toBeInTheDocument();
    expect(
      within(screen.getByRole("navigation", { name: "Main" }))
        .getAllByRole("link")
        .map((link) => link.textContent),
    ).toEqual([
      "Dashboard",
      "Operator",
      "Cores",
      "SIP Trunks",
      "Registrations",
      "Calls",
      "SMS over IP",
      "Push-to-Talk",
      "Emergency Calls",
      "Cluster",
    ]);

    fireEvent.click(screen.getByRole("link", { name: "Cores" }));
    expect(
      await screen.findByRole("heading", { level: 1, name: "Cores" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Services")).toBeInTheDocument();
    expect(screen.getByText("System")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Add Peer" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /^Edit / }),
    ).not.toBeInTheDocument();
  });

  it("logs out from the account menu", async () => {
    serve();
    renderAt("/cores");

    fireEvent.click(
      await screen.findByRole("button", { name: "Account menu" }),
    );
    expect(screen.getByText("user@example.com")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitem", { name: "Log Out" }));

    expect(
      await screen.findByRole("heading", { level: 1, name: "Login" }),
    ).toBeInTheDocument();
    await waitFor(() =>
      expect(
        vi
          .mocked(fetch)
          .mock.calls.some(
            ([input]) => String(input) === "/api/v1/auth/logout",
          ),
      ).toBe(true),
    );
  });

  it("logs out at the identity provider after a single sign-on session", async () => {
    const assign = vi.fn();
    vi.spyOn(window, "location", "get").mockReturnValue({
      ...window.location,
      assign,
    });
    serve(RoleID.Admin, "https://idp.example.com/logout?client_id=ims");
    renderAt("/diameter");

    fireEvent.click(
      await screen.findByRole("button", { name: "Account menu" }),
    );
    fireEvent.click(screen.getByRole("menuitem", { name: "Log Out" }));

    await waitFor(() =>
      expect(assign).toHaveBeenCalledWith(
        "https://idp.example.com/logout?client_id=ims",
      ),
    );
    vi.restoreAllMocks();
  });
});
