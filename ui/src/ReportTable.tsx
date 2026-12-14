import { useMemo, useState, type ReactNode } from "react";

// The scroll container belongs inside the card. Otherwise its rounded
// corners clip columns that do not fit on a narrow screen.
export function ReportTable({
  label,
  header,
  compact = false,
  className = "",
  children,
}: {
  label: string;
  header?: ReactNode;
  compact?: boolean;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div className={`overflow-x-auto ${className}`}>
      <table
        aria-label={label}
        className="trace-table"
        data-compact={compact || undefined}
      >
        {header && (
          <thead>
            <tr>{header}</tr>
          </thead>
        )}
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

export function useSorted<T, K extends string>(
  rows: T[],
  values: Record<K, (row: T) => number | string>,
) {
  const [sort, setSort] = useState<{ key: K; desc: boolean } | null>(null);
  const toggleSort = (key: K) =>
    setSort((prev) =>
      prev?.key === key ? { key, desc: !prev.desc } : { key, desc: true },
    );
  const sorted = useMemo(() => {
    if (!sort) return rows;
    const value = values[sort.key];
    return rows.toSorted((a, b) => {
      const av = value(a);
      const bv = value(b);
      const cmp =
        typeof av === "number" && typeof bv === "number"
          ? av - bv
          : String(av).localeCompare(String(bv));
      return sort.desc ? -cmp : cmp;
    });
  }, [rows, sort, values]);
  return { sorted, sort, onSort: toggleSort };
}

export function SortHeading<K extends string>({
  label,
  column,
  sort,
  onSort,
  right,
}: {
  label: string;
  column: K;
  sort: { key: K; desc: boolean } | null;
  onSort: (column: K) => void;
  right?: boolean;
}) {
  const active = sort?.key === column;
  return (
    <th
      aria-sort={active ? (sort.desc ? "descending" : "ascending") : undefined}
      className={right ? "text-right" : undefined}
    >
      <button
        type="button"
        onClick={() => onSort(column)}
        className={`microlabel relative inline-flex items-center hover:text-ink ${
          active ? "text-ink" : ""
        }`}
      >
        {label}
        {/* Keep the indicator in the gutter so sorting cannot resize columns. */}
        {active && (
          <span aria-hidden className="absolute left-full ml-1">
            {sort.desc ? "▼" : "▲"}
          </span>
        )}
      </button>
    </th>
  );
}

export function TableHead({
  labels,
  numbers,
}: {
  labels: string[];
  numbers: string[];
}) {
  return (
    <>
      {labels.map((c) => (
        <th key={c}>{c}</th>
      ))}
      {numbers.map((c) => (
        <th key={c} className="text-right">
          {c}
        </th>
      ))}
    </>
  );
}
