// It lives here rather than in router.tsx because the palette jumps to
// these same destinations, and router.tsx imports the palette — so a
// shared module is what keeps the two lists from being two lists. They had
// already drifted: the palette called /scan "Secret scan".
export const NAV: { to: string; label: string; exact?: boolean }[] = [
  { to: "/", label: "Overview", exact: true },
  { to: "/sessions", label: "Projects" },
  { to: "/usage", label: "Usage" },
  { to: "/insights", label: "Insights" },
  { to: "/commands", label: "Commands" },
  { to: "/artifacts", label: "Artifacts" },
  { to: "/scan", label: "Scan" },
  { to: "/compare", label: "Compare" },
];
