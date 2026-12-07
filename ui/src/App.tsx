import { useEffect, type ReactElement } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router-dom";
import Layout from "@/components/Layout";
import { AuthProvider, useAuth, type Permission } from "@/contexts/AuthContext";
import Calls from "@/pages/Calls";
import Cluster from "@/pages/Cluster";
import ClusterJoin from "@/pages/ClusterJoin";
import Cores from "@/pages/Cores";
import Dashboard from "@/pages/Dashboard";
import Initialize from "@/pages/Initialize";
import Login from "@/pages/Login";
import Operator from "@/pages/Operator";
import Profile from "@/pages/Profile";
import Registrations from "@/pages/Registrations";
import SingleSignOn from "@/pages/SingleSignOn";
import SMS from "@/pages/SMS";
import Emergency from "@/pages/Emergency";
import SIPMessages from "@/pages/SIPMessages";
import SIPTrunks from "@/pages/SIPTrunks";
import UserDetail from "@/pages/UserDetail";
import Users from "@/pages/Users";
import PushToTalk from "@/pages/mcptt/PushToTalk";
import { forgetReturnPath, returnPath } from "@/utils/returnPath";

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route path="/initialize" element={<Initialize />} />
      <Route path="/initialize/join" element={<ClusterJoin />} />
      <Route
        path="*"
        element={
          <AuthProvider>
            <Layout>
              <Pages />
            </Layout>
          </AuthProvider>
        }
      />
    </Routes>
  );
}

const pages: { path: string; element: ReactElement; permission: Permission }[] =
  [
    { path: "/dashboard", element: <Dashboard />, permission: "diameter:read" },
    { path: "/cores", element: <Cores />, permission: "diameter:read" },
    {
      path: "/sip-trunks",
      element: <SIPTrunks />,
      permission: "sip_trunk:read",
    },
    { path: "/sms", element: <SMS />, permission: "ip_sm_gw:read" },
    {
      path: "/emergency",
      element: <Navigate to="/emergency/settings" replace />,
      permission: "emergency:read",
    },
    {
      path: "/emergency/:tab",
      element: <Emergency />,
      permission: "emergency:read",
    },
    { path: "/operator", element: <Operator />, permission: "operator:read" },
    {
      path: "/registrations",
      element: <Registrations />,
      permission: "registration:read",
    },
    { path: "/calls", element: <Calls />, permission: "call_record:read" },
    {
      path: "/calls/sip-messages",
      element: <SIPMessages />,
      permission: "sip_message:read",
    },
    {
      path: "/ptt",
      element: <Navigate to="/ptt/groups" replace />,
      permission: "mcptt:read",
    },
    { path: "/ptt/:tab", element: <PushToTalk />, permission: "mcptt:read" },
    { path: "/users", element: <Users />, permission: "user:admin" },
    {
      path: "/single-sign-on",
      element: <SingleSignOn />,
      permission: "oidc:read",
    },
    { path: "/cluster", element: <Cluster />, permission: "cluster:read" },
    {
      path: "/users/:email",
      element: <UserDetail />,
      permission: "user:admin",
    },
  ];

function Pages() {
  const auth = useAuth();
  const home = auth.can("diameter:read") ? "/dashboard" : "/profile";

  return (
    <Routes>
      {pages
        .filter(({ permission }) => auth.can(permission))
        .map(({ path, element }) => (
          <Route key={path} path={path} element={element} />
        ))}
      <Route path="/profile" element={<Profile />} />
      <Route path="*" element={<Home home={home} />} />
    </Routes>
  );
}

function Home({ home }: { home: string }) {
  const { pathname } = useLocation();
  const target = (pathname === "/" && returnPath()) || home;

  useEffect(() => forgetReturnPath(), []);

  return <Navigate to={target} replace />;
}
