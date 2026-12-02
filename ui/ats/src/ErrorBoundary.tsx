import { Component, type ErrorInfo, type ReactNode } from "react";

/**
 * Last line of defence: a render error anywhere in Hire shows a calm page
 * with a way out instead of a blank screen.
 */
export class ErrorBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error("Hire crashed", error, info.componentStack);
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <main className="flex min-h-screen items-center justify-center bg-page px-4">
        <div className="panel max-w-md text-center" role="alert">
          <h1 className="text-2xl">Something went wrong</h1>
          <p className="mt-2 text-secondary">This page hit a problem. Reloading usually fixes it; your work is saved.</p>
          <div className="mt-6 flex justify-center gap-3">
            <button type="button" className="btn-primary" onClick={() => window.location.reload()}>
              Reload
            </button>
            <a className="btn-secondary" href="/ats/">
              Back to Hire
            </a>
          </div>
        </div>
      </main>
    );
  }
}
