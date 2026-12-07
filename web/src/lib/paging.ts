import { useInfiniteQuery, type QueryKey } from "@tanstack/react-query";

/** Lists paged with `before=<last id>`: a full page means there may be more. */
export function useBeforePages<T extends { id: string | number }, B extends string | number = T["id"] & (string | number)>(
  key: QueryKey,
  fetch: (before: B | undefined, limit: number) => Promise<T[]>,
  limit = 50,
  enabled = true,
) {
  const q = useInfiniteQuery({
    queryKey: key,
    initialPageParam: undefined as B | undefined,
    queryFn: ({ pageParam }) => fetch(pageParam as B | undefined, limit),
    getNextPageParam: (last) => (last.length === limit ? (last[last.length - 1]!.id as B) : undefined),
    enabled,
  });
  return { ...q, rows: q.data?.pages.flat() };
}

type Page<T> = { data: T[]; meta?: { pagination?: { next_cursor?: string } } };

/** Lists paged with an opaque `cursor` from meta.pagination. */
export function useCursorPages<T>(key: QueryKey, fetch: (cursor: string | undefined) => Promise<Page<T>>, enabled = true) {
  const q = useInfiniteQuery({
    queryKey: key,
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) => fetch(pageParam as string | undefined),
    getNextPageParam: (last) => last.meta?.pagination?.next_cursor,
    enabled,
  });
  return { ...q, rows: q.data?.pages.flatMap((p) => p.data) };
}
