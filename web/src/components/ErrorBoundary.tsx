import { Component, type ReactNode } from 'react';

interface ErrorBoundaryProps {
  children: ReactNode;
}

interface ErrorBoundaryState {
  error: Error | null;
}

export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  override state: ErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { error };
  }

  override render(): ReactNode {
    if (this.state.error) {
      return (
        <div
          role="alert"
          className="max-w-xl mx-auto my-12 p-6 rounded-xl border border-[var(--destructive)]/40 bg-[var(--card)] space-y-3"
        >
          <h2 className="text-base font-semibold m-0">Something went wrong in the workbench</h2>
          <p className="text-xs text-[var(--muted-foreground)] font-mono m-0">
            {this.state.error.message}
          </p>
          <button
            type="button"
            onClick={() => this.setState({ error: null })}
            className="px-3 py-1.5 rounded-lg text-xs font-medium bg-[var(--primary)] text-[var(--primary-foreground)] cursor-pointer"
          >
            Recover Workbench
          </button>
        </div>
      );
    }
    return this.props.children;
  }
}
