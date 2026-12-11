import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date } from "@/lib/format";
import { Badge, Button, Checkbox, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, PageHeader, Panel, useToast } from "@/ui";

export default function Roles() {
  const { t } = useTranslation();
  const { can } = useAuth();
  // The API returns every role in one response (no pagination), so sorting
  // on the client is honest. Unsorted, the API's order is kept: system first.
  const roles = useQuery({ queryKey: ["admin", "roles"], queryFn: () => unwrap(api.GET("/api/v1/admin/roles")).then((r) => r.data) });
  const [edit, setEdit] = useState<Schemas["Role"] | "new" | null>(null);
  return (
    <>
      <PageHeader
        title={t("nav.roles")}
        description={t("roles.lead")}
        actions={can("roles:write") && <Button variant="primary" onClick={() => setEdit("new")}>{t("roles.new")}</Button>}
      />
      <Panel flush>
        <DataTable<Schemas["Role"]>
          rows={roles.data}
          loading={roles.isLoading}
          error={roles.error}
          onRetry={() => void roles.refetch()}
          rowKey={(r) => r.id}
          columns={[
            {
              key: "name",
              header: t("roles.name"),
              primary: true,
              sort: (r) => r.name,
              cell: (r) => (
                <span className="flex flex-col">
                  <span className="font-medium">{r.name}</span>
                  {r.description && <span className="text-[12.5px] text-muted">{r.description}</span>}
                </span>
              ),
            },
            {
              key: "type",
              header: t("filters.roleType"),
              sort: (r) => (r.is_system ? 0 : 1),
              cell: (r) => (r.is_system ? <Badge dot={false}>{t("roles.system")}</Badge> : t("filters.roleCustom")),
            },
            {
              key: "perms",
              header: t("filters.permissions"),
              sort: (r) => r.permissions.length,
              cell: (r) =>
                r.permissions.length ? (
                  <span className="flex flex-wrap justify-end gap-1.5 md:justify-start">
                    {r.permissions.map((p) => (
                      <code key={p} className="rounded-[var(--radius-sm)] bg-surface-2 px-1.5 py-0.5 text-[12px]">{p}</code>
                    ))}
                  </span>
                ) : (
                  <span className="text-muted">{t("roles.noPermissions")}</span>
                ),
            },
            { key: "updated", header: t("filters.updated"), desktopOnly: true, sort: (r) => Date.parse(r.updated_at), cell: (r) => <span className="whitespace-nowrap">{date(r.updated_at)}</span> },
            {
              key: "x",
              header: <span className="sr-only">{t("common.actions")}</span>,
              cell: (r) => !r.is_system && can("roles:write") && <Button size="sm" variant="ghost" onClick={() => setEdit(r)}>{t("admin.change")}</Button>,
            },
          ]}
          empty={<Empty title={t("common.none")} />}
        />
      </Panel>
      {edit && <RoleEditor role={edit === "new" ? null : edit} onClose={() => setEdit(null)} />}
    </>
  );
}

function RoleEditor({ role, onClose }: { role: Schemas["Role"] | null; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const perms = useQuery({ queryKey: ["admin", "permissions"], queryFn: () => unwrap(api.GET("/api/v1/admin/permissions")).then((r) => r.data) });
  const [name, setName] = useState(role?.name ?? "");
  const [description, setDescription] = useState(role?.description ?? "");
  const [chosen, setChosen] = useState<string[]>(role?.permissions ?? []);
  const done = () => {
    void qc.invalidateQueries({ queryKey: ["admin", "roles"] });
    toast(t("common.saved"));
    onClose();
  };
  const save = useMutation({
    mutationFn: () =>
      role
        ? unwrap(api.PATCH("/api/v1/admin/roles/{roleID}", { params: { path: { roleID: role.id } }, body: { description, permissions: chosen } }))
        : unwrap(api.POST("/api/v1/admin/roles", { body: { name: name.trim(), description, permissions: chosen } })),
    onSuccess: done,
  });
  const del = useMutation({ mutationFn: () => unwrap(api.DELETE("/api/v1/admin/roles/{roleID}", { params: { path: { roleID: role!.id } } })), onSuccess: done });
  // Group the catalogue by resource ("users:read" → "users").
  const groups = new Map<string, { name: string; description: string }[]>();
  for (const p of perms.data ?? []) {
    const g = p.name.split(":")[0]!;
    groups.set(g, [...(groups.get(g) ?? []), p]);
  }
  const fe = fieldErrors(save.error);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={role ? t("roles.edit", { name: role.name }) : t("roles.new")} wide>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={t("roles.name")} hint={role ? undefined : t("roles.nameHint")} error={fe.name}>
            {(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} disabled={!!role} required pattern="[a-z][a-z0-9_]*" maxLength={64} />}
          </Field>
          <Field label={t("roles.description")} error={fe.description}>
            {(p) => <Input {...p} value={description} onChange={(e) => setDescription(e.target.value)} maxLength={500} />}
          </Field>
        </div>
        <div className="grid gap-x-6 gap-y-4 sm:grid-cols-2">
          {[...groups].map(([g, ps]) => (
            <fieldset key={g}>
              <legend className="mb-1.5 text-[12px] font-medium uppercase tracking-[0.06em] text-muted">{g}</legend>
              <div className="flex flex-col gap-1.5">
                {ps.map((p) => (
                  <Checkbox
                    key={p.name}
                    label={<span title={p.description}>{p.name.split(":").slice(1).join(":")}<span className="text-muted"> · {p.description}</span></span>}
                    checked={chosen.includes(p.name)}
                    onChange={(e) => setChosen(e.target.checked ? [...chosen, p.name] : chosen.filter((x) => x !== p.name))}
                  />
                ))}
              </div>
            </fieldset>
          ))}
        </div>
        <p className="text-[13px] text-muted">{t("roles.escalation")}</p>
        <ErrorNote error={save.error ?? del.error} />
        <DialogActions>
          {role && (
            <Button variant="danger" className="sm:mr-auto" busy={del.isPending} onClick={() => del.mutate()}>
              {t("roles.delete")}
            </Button>
          )}
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={save.isPending}>
            {t("common.save")}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
