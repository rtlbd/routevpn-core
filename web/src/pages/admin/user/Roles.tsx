import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { Badge, Button, Checkbox, ErrorNote, Panel, useToast } from "@/ui";

export function Roles({ userId, self }: { userId: string; self: boolean }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const key = ["admin", "user", userId, "roles"];
  const mine = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}/roles", { params: { path: { userID: userId } } })).then((r) => r.data.roles) });
  const all = useQuery({ queryKey: ["admin", "roles"], queryFn: () => unwrap(api.GET("/api/v1/admin/roles")).then((r) => r.data) });
  const [edit, setEdit] = useState<string[] | null>(null);
  const save = useMutation({
    mutationFn: (roles: string[]) => unwrap(api.PUT("/api/v1/admin/users/{userID}/roles", { params: { path: { userID: userId } }, body: { roles } })),
    onSuccess: () => {
      setEdit(null);
      toast(t("common.saved"));
      void qc.invalidateQueries({ queryKey: key });
    },
  });
  const editable = can("roles:assign") && !self;
  return (
    <Panel
      title={t("nav.roles")}
      actions={
        editable &&
        (edit ? (
          <>
            <Button size="sm" onClick={() => setEdit(null)}>
              {t("common.cancel")}
            </Button>
            <Button size="sm" variant="primary" busy={save.isPending} onClick={() => save.mutate(edit)}>
              {t("common.save")}
            </Button>
          </>
        ) : (
          <Button size="sm" variant="ghost" onClick={() => setEdit(mine.data ?? [])}>
            {t("admin.change")}
          </Button>
        ))
      }
    >
      {edit ? (
        <div className="flex flex-col gap-2.5">
          {all.data?.map((r) => (
            <Checkbox
              key={r.id}
              label={
                <span>
                  <span className="font-medium">{r.name}</span>
                  {r.description && <span className="text-muted"> · {r.description}</span>}
                </span>
              }
              checked={edit.includes(r.name)}
              onChange={(e) => setEdit(e.target.checked ? [...edit, r.name] : edit.filter((x) => x !== r.name))}
            />
          ))}
          <p className="text-[13px] text-muted">{t("admin.rolesNeedMfa")}</p>
          <ErrorNote error={save.error} />
        </div>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {mine.data?.map((r) => (
            <Badge key={r} tone={r === "customer" ? "neutral" : "info"} dot={false}>
              {r}
            </Badge>
          ))}
        </div>
      )}
    </Panel>
  );
}
