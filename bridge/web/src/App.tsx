import { useEffect, useState } from 'react';
import { Routes, Route, Navigate, useLocation, useSearchParams } from 'react-router-dom';
import { sameSitePath, dshHandoffUrl } from '@/lib/nextPath';
import { ApiError } from '@/api/client';
import { getStatus } from '@/api/status';
import { useAuthStore } from '@/store/auth';
import Layout from '@/components/Layout/Layout';
import Login from '@/pages/Login';
import Usage from '@/pages/Usage';
import ProjectDetail from '@/pages/Projects/ProjectDetail';
import RoleSettings from '@/pages/Roles/RoleSettings';
import SessionList from '@/pages/Sessions/SessionList';
import SessionChat from '@/pages/Sessions/SessionChat';
import { ChatListRedirect, ChatRoleRedirect } from '@/pages/Sessions/chatRedirects';
import SystemConfig from '@/pages/System/Config';
import LibraryPage from './pages/Library/LibraryPage';
import ProviderList from '@/pages/Providers/ProviderList';
import MemberModels from '@/pages/Providers/MemberModels';
import SkillList from '@/pages/Skills/SkillList';
import SetupWizard from '@/pages/Setup/SetupWizard';
import RoleList from '@/pages/Roles/RoleList';
import DevicesRedirect from '@/pages/Devices/DevicesRedirect';
import AppList from '@/pages/Apps/AppList';
import LivestreamDashboard from '@/pages/Livestreams/LivestreamDashboard';
import WikiGalaxyPage from '@/pages/Wiki/WikiGalaxyPage';
import PluginHubPage from '@/pages/Plugins/PluginHubPage';
import NotFound from '@/pages/NotFound';
import ImageGenPage from '@/pages/ImageGen/ImageGenPage';
import GateSettingsPage from '@/pages/Gate/GateSettings';
import FeaturesPage from '@/pages/Features/FeaturesPage';
import IsolationPage from '@/pages/Isolation/IsolationPage';
import ForumPage from '@/pages/Forum/ForumPage';
import GlobalTasks from '@/pages/Tasks/GlobalTasks';
import InboxPage from '@/pages/Inbox/InboxPage';
import MobileControlPage from '@/pages/MobileControl/MobileControlPage';
import ReviewPage from '@/pages/Review/ReviewPage';
import DesktopShell from '@/pages/Desktop/DesktopShell';
import KeyRequestPage from '@/pages/KeyRequest/KeyRequestPage';

/** An old page path now shown on another page: go there and keep ?embed=desktop and the rest. */
function KeepQueryRedirect({ to }: { to: string }) {
  const { search } = useLocation();
  return <Navigate to={{ pathname: to, search }} replace />;
}

function ProtectedRoute({ children }: { children: React.ReactNode }) {
  const isAuthenticated = useAuthStore((s) => s.isAuthenticated);
  const location = useLocation();
  // Carry the query along: the bridge prints links like /?token=…&next=… and the old redirect
  // dropped everything after the path, so the token never reached the login form.
  let search = location.search;
  // A deep link without `next` (typed URL, bookmark) would otherwise land on `/` after login.
  // The path travels as `next`; an explicit `next` in the URL still wins, and AfterLogin keeps
  // refusing off-site targets, so this does not open a redirect hole.
  if (!(new URLSearchParams(search)).has('next') && location.pathname !== '/') {
    const params = new URLSearchParams(search);
    params.set('next', location.pathname + location.search);
    search = `?${params.toString()}`;
  }
  if (!isAuthenticated) return <Navigate to={{ pathname: '/login', search }} replace />;
  return <>{children}</>;
}

// The sidebar's "add platform" and "add role" both open /setup with different queries: a fresh
// wizard for each, not the step the other one was on.
function SetupRoute() {
  const [params] = useSearchParams();
  return <SetupWizard key={params.toString()} />;
}

// After logging in from a link like /login?token=…&next=/setup, go to `next` (same-site paths only).
function AfterLogin() {
  const [params] = useSearchParams();
  const token = useAuthStore((s) => s.token);
  // A /dsh/ page needs a full load (#3149); everything else is an SPA route.
  const handoff = dshHandoffUrl(params.get('next'));
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (!handoff) return;
    let cancelled = false;
    // Check the saved token first: the proxy sends a stale one straight back here, which would loop
    // forever. A 401 signs out (main.tsx), so the sign-in form shows with `next` still in the URL.
    getStatus().then(
      () => { if (!cancelled) window.location.replace(handoff); },
      (e) => { if (!cancelled && !(e instanceof ApiError && e.status === 401)) setFailed(true); },
    );
    return () => { cancelled = true; };
  }, [handoff]);
  if (handoff) return failed ? <Navigate to="/" replace /> : null;
  return <Navigate to={sameSitePath(params.get('next'))} replace />;
}

export default function App() {
  const isAuthenticated = useAuthStore((s) => s.isAuthenticated);
  const token = useAuthStore((s) => s.token);
  const [params] = useSearchParams();
  const launchToken = params.get('token');
  const needsLogin = !isAuthenticated || !!launchToken && launchToken !== token;

  return (
    <Routes>
      <Route path="/login" element={needsLogin ? <Login /> : <AfterLogin />} />
      {/* #2453: the desktop windows' page — sidebar over the channels, panel, pairing and settings, no top bar */}
      <Route path="/desktop" element={<ProtectedRoute><DesktopShell /></ProtectedRoute>} />
      {/* "bothouse provider ask-key": the small key page the desktop window pops up */}
      <Route path="/key-request" element={<ProtectedRoute><KeyRequestPage /></ProtectedRoute>} />
      <Route element={<ProtectedRoute><Layout /></ProtectedRoute>}>
        <Route index element={<KeepQueryRedirect to="/roles" />} />
        <Route path="usage" element={<Usage />} />
        {/* 全局任务与定时 (#2739): every channel's board + cron + timers; the old pages point here */}
        <Route path="tasks" element={<GlobalTasks />} />
        <Route path="task-tracker" element={<KeepQueryRedirect to="/tasks" />} />
        <Route path="setup" element={<SetupRoute />} />
        <Route path="roles" element={<RoleList />} />
        <Route path="roles/:source/:name" element={<RoleSettings />} />
        <Route path="devices" element={<DevicesRedirect />} />
        <Route path="wiki-galaxy" element={<WikiGalaxyPage />} />
        <Route path="apps" element={<AppList />} />
        <Route path="livestreams" element={<LivestreamDashboard />} />
        {/* 闸门设置 (#217): 装好以后改谁在什么时候接话，不用重装 */}
        <Route path="gate" element={<GateSettingsPage />} />
        <Route path="features" element={<FeaturesPage />} />
        <Route path="mobile" element={<MobileControlPage />} />
        <Route path="isolation" element={<IsolationPage />} />
        <Route path="forum" element={<ForumPage />} />
        <Route path="inbox" element={<InboxPage />} />
        <Route path="review" element={<ReviewPage />} />
        <Route path="plugins" element={<PluginHubPage />} />
        <Route path="plugins/dsh" element={<KeepQueryRedirect to="/plugins" />} />
        <Route path="plugins/pet" element={<Navigate to="/plugins" replace />} />
        <Route path="pet" element={<Navigate to="/plugins" replace />} />
        <Route path="projects" element={<KeepQueryRedirect to="/roles" />} />
        <Route path="projects/:name" element={<ProjectDetail />} />
        <Route path="sessions" element={<SessionList />} />
        <Route path="sessions/:project" element={<SessionChat />} />
        <Route path="sessions/:project/:id" element={<SessionChat />} />
        <Route path="providers" element={<ProviderList />} />
        <Route path="models" element={<MemberModels />} />
        <Route path="bridge" element={<DevicesRedirect />} />
        <Route path="skills" element={<SkillList />} />
        <Route path="chat" element={<ChatListRedirect />} />
        <Route path="chat/:name" element={<ChatRoleRedirect />} />
        <Route path="cron" element={<KeepQueryRedirect to="/tasks" />} />
        <Route path="library" element={<LibraryPage />} />
        <Route path="image-gen" element={<ImageGenPage />} />
        <Route path="system" element={<SystemConfig />} />
        <Route path="*" element={<NotFound />} />
      </Route>
    </Routes>
  );
}
