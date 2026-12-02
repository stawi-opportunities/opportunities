import { Component, type ErrorInfo, type ReactNode } from "react";
import { BRAND } from "@design/brand";

/**
 * A render error anywhere in admin shows a page with a way out instead of a
 * blank screen. Data already saved is not affected.
 */
export class ErrorBoundary extends Component<
  { children: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error("Admin crashed", error, info.componentStack);
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <main className="flex min-h-screen items-center justify-center bg-page px-4">
        <div className="panel max-w-md text-center" role="alert">
          <h1 className="text-2xl">Something went wrong</h1>
          <p className="mt-2 text-secondary">
            This page hit a problem. Reloading usually fixes it.
          </p>
          <div className="mt-6 flex justify-center gap-3">
            <button
              type="button"
              className="btn-primary"
              onClick={() => window.location.reload()}
            >
              Reload
            </button>
            <a className="btn-secondary" href="/admin/">
              Back to {BRAND.adminName}
            </a>
          </div>
        </div>
      </main>
    );
  }
}
