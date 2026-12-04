import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { router } from "./router";
import { ErrorBoundary } from "./ErrorState";
import { startLive } from "./live";
import "./styles.css";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: { staleTime: 15_000, retry: 1 },
  },
});

startLive(queryClient);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    {/* The outermost floor: the router has its own error component for
        route failures, this catches anything above or around it. */}
    <ErrorBoundary scope="ccpeek">
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </ErrorBoundary>
  </StrictMode>,
);
