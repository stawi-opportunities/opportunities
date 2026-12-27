import { Navigate, Route, Routes, useSearchParams } from "react-router-dom";
import { Layout } from "@/components/Layout";
import { POSTS_TO_REVIEW, useAccess } from "@/components/access";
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
import { UsersSettings } from "@/pages/UsersSettings";
import { ThesaAdmin } from "@/pages/ThesaAdmin";

/**
 * The Jobs page pinned to Posts to review: the only view a moderator has
 * (the api lets moderators list and decide held posts, nothing else).
 */
function PostsToReview() {
  const [params] = useSearchParams();
  if (params.get("review") !== "posts" || [...params.keys()].some((k) => k !== "review" && k !== "q" && k !== "page")) {
    return <Navigate to={POSTS_TO_REVIEW} replace />;
  }
  return <JobsList />;
}

export function AdminRoutes() {
  const access = useAccess();

  if (access === "moderator") {
    return (
      <Routes>
        <Route path="/" element={<Layout />}>
          <Route index element={<Navigate to={POSTS_TO_REVIEW} replace />} />
          <Route path="jobs" element={<PostsToReview />} />
        </Route>
        <Route path="*" element={<Navigate to={POSTS_TO_REVIEW} replace />} />
      </Routes>
    );
  }

  return (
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
        <Route path="thesa" element={<ThesaAdmin />} />
        <Route path="payer-reviews" element={<PayerReviews />} />
        <Route path="opt-outs" element={<OptOuts />} />
        <Route path="users" element={<UsersSettings />} />
        <Route path="variants/:id" element={<VariantTrace />} />
        <Route path="opportunities/:slug" element={<OpportunityTrace />} />
        <Route path="seeds/:id/digest" element={<SeedDigest />} />
        <Route path="definitions" element={<DefinitionsList />} />
        <Route path="definitions/:type/:name" element={<DefinitionEditor />} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  );
}
