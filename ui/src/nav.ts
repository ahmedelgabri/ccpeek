// Finder keeps matches and their previews open. The palette remains the
// quick route to a single result from any page.
//
// It lives here rather than in router.tsx because the palette jumps to
// these same destinations, and router.tsx imports the palette — so a
// shared module is what keeps the two lists from being two lists. They had
// already drifted: the palette called /scan "Secret scan".
export const NAV: { to: string; label: string; exact?: boolean }[] = [
  { to: "/", label: "Overview", exact: true },
  { to: "/live", label: "Live" },
  { to: "/sessions", label: "Sessions" },
  { to: "/workspaces", label: "Projects" },
  { to: "/find", label: "Find" },
  { to: "/usage", label: "Usage" },
  { to: "/insights", label: "Insights" },
  { to: "/commands", label: "Commands" },
  { to: "/artifacts", label: "Artifacts" },
  { to: "/scan", label: "Scan" },
  { to: "/compare", label: "Compare" },
];
