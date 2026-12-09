import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, Routes, Route, Navigate } from "react-router-dom";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ToastProvider } from "@/components/ui";
import { AppGate } from "@/components/AppGate";
import { ErrorBoundary } from "@/components/ErrorBoundary";
import { Layout } from "@/components/Layout";
import { SourceList } from "@/pages/SourceList";
import { SourceTrace } from "@/pages/SourceTrace";
import { SourceCreate } from "@/pages/SourceCreate";
import { VariantTrace } from "@/pages/VariantTrace";
import { OpportunityTrace } from "@/pages/OpportunityTrace";
import { SeedDigest } from "@/pages/SeedDigest";
import { DefinitionsList } from "@/pages/DefinitionsList";
import { DefinitionEditor } from "@/pages/DefinitionEditor";
import { OpsOverview } from "@/pages/OpsOverview";
import { JobsList } from "@/pages/JobsList";
import { Rejections } from "@/pages/Rejections";
import { Settings } from "@/pages/Settings";
import { Operations } from "@/pages/Operations";
import { AuditLog } from "@/pages/AuditLog";
import { PayerReviews } from "@/pages/PayerReviews";
import { OptOuts } from "@/pages/OptOuts";
import "@/styles/admin.css";

// Pages call useQuery/useToast; without these providers they throw and the
// signed-in admin renders a blank screen.
const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: 1, refetchOnWindowFocus: false } },
});

const container = document.getElementById("admin-root");
if (!container) throw new Error("admin-root element missing");

createRoot(container).render(
  <StrictMode>
    <ErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <ToastProvider>
          <BrowserRouter basename="/admin">
            <AppGate>
              <Routes>
                <Route path="/" element={<Layout />}>
                  <Route index element={<OpsOverview />} />
                  <Route path="sources" element={<SourceList />} />
                  <Route path="sources/new" element={<SourceCreate />} />
                  <Route path="sources/:id" element={<SourceTrace />} />
                  <Route path="jobs" element={<JobsList />} />
                  <Route path="rejections" element={<Rejections />} />
                  <Route path="settings" element={<Settings />} />
                  <Route path="operations" element={<Operations />} />
                  <Route path="audit" element={<AuditLog />} />
                  <Route path="payer-reviews" element={<PayerReviews />} />
                  <Route path="opt-outs" element={<OptOuts />} />
                  <Route path="variants/:id" element={<VariantTrace />} />
                  <Route
                    path="opportunities/:slug"
                    element={<OpportunityTrace />}
                  />
                  <Route path="seeds/:id/digest" element={<SeedDigest />} />
                  <Route path="definitions" element={<DefinitionsList />} />
                  <Route
                    path="definitions/:type/:name"
                    element={<DefinitionEditor />}
                  />
                </Route>
                <Route path="*" element={<Navigate to="/" replace />} />
              </Routes>
            </AppGate>
          </BrowserRouter>
        </ToastProvider>
      </QueryClientProvider>
    </ErrorBoundary>
  </StrictMode>,
);
