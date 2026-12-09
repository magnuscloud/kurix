import type { ReactNode } from "react";

interface PageProps {
  title: string;
  subtitle?: string;
  actions?: ReactNode;
  loading?: boolean;
  error?: string;
  refreshedAt?: Date;
  onRefresh?: () => void;
  children: ReactNode;
}

/** Common page frame: title bar, refresh control, error banner. */
export function Page({ title, subtitle, actions, loading, error, refreshedAt, onRefresh, children }: PageProps) {
  return (
    <section className="page">
      <header className="page-header">
        <div>
          <h1>{title}</h1>
          {subtitle && <p className="muted">{subtitle}</p>}
        </div>
        <div className="page-actions">
          {actions}
          {onRefresh && (
            <button type="button" className="btn" onClick={onRefresh} disabled={loading}>
              {loading ? "Refreshing…" : "Refresh"}
            </button>
          )}
        </div>
      </header>
      {refreshedAt && <p className="muted small">Updated {refreshedAt.toLocaleTimeString()} · auto-refresh every 30s</p>}
      {error && (
        <div className="alert" role="alert">
          <strong>Could not load data.</strong> {error}
        </div>
      )}
      {children}
    </section>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="empty">{children}</div>;
}
