interface LoadingSkeletonProps {
  rows?: number;
  type?: "text" | "card" | "table-row";
}

const widths = ["w-1/4", "w-1/6", "w-1/5", "w-1/6"];

export function LoadingSkeleton({ rows = 3, type = "text" }: LoadingSkeletonProps) {
  let inner;
  if (type === "card") {
    inner = (
      <div className="flex flex-col gap-3 rounded-xl border border-muted bg-surface p-5">
        <span className="skeleton h-4 w-1/2" />
        <span className="skeleton h-3.5 w-11/12" />
        <span className="skeleton h-3.5 w-2/3" />
      </div>
    );
  } else if (type === "table-row") {
    inner = Array.from({ length: rows }, (_, i) => (
      <div key={i} className="flex gap-3 border-b border-muted px-2.5 py-2.5">
        {widths.map((w, j) => (
          <span key={j} className={`skeleton h-3.5 ${w}`} />
        ))}
      </div>
    ));
  } else {
    inner = (
      <div className="flex flex-col gap-2.5">
        {Array.from({ length: rows }, (_, i) => (
          <span
            key={i}
            className={`skeleton h-3.5 ${i === 0 ? "w-2/3" : i === rows - 1 ? "w-2/5" : "w-5/6"}`}
          />
        ))}
      </div>
    );
  }

  return (
    <div aria-busy="true" role="status" aria-label="Loading">
      {inner}
    </div>
  );
}
