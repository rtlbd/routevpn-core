import type { Schemas } from "@/api/client";
import type { paths } from "@/api/schema";
import type { ApiDocPage } from "./search";

/*
 * The API guide of the reseller area (ADR-0052): which requests it shows,
 * with the bodies and answers of the real contract. The types come from
 * schema.d.ts, so a renamed or newly required field stops the build;
 * apidocs.test.ts compares the rest (permission, path, idempotency, errors)
 * with the OpenAPI document. The words are in i18n (`apiDocs`).
 */

export type Lang = "curl" | "go" | "php" | "python" | "node" | "rust";
export const LANGS: readonly [Lang, string][] = [["curl", "cURL"], ["go", "Go"], ["php", "PHP"], ["python", "Python"], ["node", "Node"], ["rust", "Rust"]];

type DeepPartial<T> = T extends (infer U)[] ? DeepPartial<U>[] : T extends object ? { [K in keyof T]?: DeepPartial<T[K]> } : T;
type Json<T> = T extends { content: { "application/json": infer B } } ? B : never;
type Op<P extends keyof paths, M extends "get" | "post"> = Exclude<paths[P][M], undefined>;
type BodyOf<O> = O extends { requestBody: infer R } ? Json<R> : undefined;
type AnswerOf<O> = O extends { responses: infer R } ? { [S in keyof R]: S extends 200 | 201 ? (Json<R[S]> extends { data: infer D } ? D : never) : never }[keyof R] : never;

export type Scope = "read" | Schemas["ResellerAPIKeyScopes"][number];
export type DocId = Exclude<ApiDocPage, "start" | "safe" | "limits" | "errors">;
export interface Doc {
  id: DocId;
  method: "GET" | "POST";
  /** The contract's path, with its parameters. */
  path: string;
  scope: Scope;
  body?: Record<string, string | number>;
  /** Body fields that may be left out. */
  optional: readonly string[];
  /** Needs an Idempotency-Key header. */
  idem: boolean;
  answer: object;
  /** Answer fields that are explained (`apiDocs.<id>.fields`). */
  fields: readonly string[];
  note: boolean;
}

type Extra = { optional?: readonly string[]; idem?: boolean; fields?: readonly string[]; note?: boolean };
const rest = (x: Extra) => ({ optional: x.optional ?? [], idem: x.idem ?? false, fields: x.fields ?? [], note: x.note ?? false });

function get<P extends keyof paths>(id: DocId, path: P, x: Extra & { answer: DeepPartial<AnswerOf<Op<P, "get">>> }): Doc {
  return { id, method: "GET", path, scope: "read", answer: x.answer as object, ...rest(x) };
}
function post<P extends keyof paths>(id: DocId, path: P, scope: Scope, x: Extra & { body: BodyOf<Op<P, "post">>; answer: DeepPartial<AnswerOf<Op<P, "post">>> }): Doc {
  return { id, method: "POST", path, scope, body: x.body as Doc["body"], answer: x.answer as object, ...rest(x) };
}

const PLAN = "01934cd2-7196-79d8-81b9-87c2dbcbe89c";
/** What the samples put in place of a path's parameters. */
export const SAMPLE_IDS: Record<string, string> = { batchID: "0193701e-16e9-7aae-8eb8-163a49611da4", userID: "0193ea39-da1e-7986-8f74-693b98c60983" };
const BATCH = SAMPLE_IDS.batchID, USER = SAMPLE_IDS.userID;

export const DOC_GROUPS: readonly { id: "cards" | "customers" | "account"; docs: readonly Doc[] }[] = [
  {
    id: "cards",
    docs: [
      post("make", "/api/v1/reseller/card-batches", "cards", {
        body: { reference: "order-1042", name: "Website", plan_id: PLAN, count: 1 },
        answer: { batch: { id: BATCH, name: "Website", count: 1 }, numbers: ["727269615803"], transaction: { amount_minor: -8000, balance_after: 592000 } },
        fields: ["numbers", "batch.id"],
        note: true,
      }),
      post("again", "/api/v1/reseller/card-batches/{batchID}/export", "cards", {
        body: undefined,
        answer: { batch: { id: BATCH, name: "Website" }, cards: [{ serial: 1, number: "727269615803" }], unavailable: 0 },
        note: true,
      }),
      get("batch", "/api/v1/reseller/card-batches/{batchID}", {
        answer: { id: BATCH, name: "Website", count: 40, status: "active", counts: { not_active: 23, active: 17, expired: 0 } },
      }),
    ],
  },
  {
    id: "customers",
    docs: [
      post("customer", "/api/v1/reseller/customers", "customers", {
        body: { email: "customer@example.com", password: "choose-a-password", name: "Rahim", plan_id: PLAN },
        optional: ["name", "plan_id"],
        idem: true,
        answer: { user_id: USER, email: "customer@example.com", status: "active" },
        fields: ["user_id"],
      }),
      post("sell", "/api/v1/reseller/customers/{userID}/subscriptions", "customers", {
        body: { plan_id: PLAN },
        idem: true,
        answer: { subscription: { status: "active", ends_at: "2027-01-23T09:30:00Z" }, transaction: { amount_minor: -8000, balance_after: 592000 } },
        fields: ["ends_at"],
      }),
    ],
  },
  {
    id: "account",
    docs: [
      get("balance", "/api/v1/reseller/account", { answer: { name: "Karim Telecom", status: "active", currency: "BDT", balance_minor: 600000 }, fields: ["balance_minor"] }),
      get("plans", "/api/v1/reseller/plans", {
        answer: [{ plan_id: PLAN, plan_name: "Standard", duration_days: 30, wholesale_minor: 8000, retail_minor: 10000 }],
        fields: ["plan_id", "wholesale_minor"],
      }),
      get("ledger", "/api/v1/reseller/transactions", {
        answer: [{ id: 812, kind: "card_batch", amount_minor: -8000, balance_after: 592000, created_at: "2026-12-24T06:21:00Z" }],
      }),
    ],
  },
];
export const DOCS: readonly Doc[] = DOC_GROUPS.flatMap((g) => g.docs);

/** The errors a program should handle, with their HTTP status. */
export const DOC_ERRORS = [
  [401, "unauthenticated"],
  [403, "forbidden"],
  [404, "not_found"],
  [409, "insufficient_balance"],
  [409, "spend_limit_reached"],
  [409, "conflict"],
  [409, "already_done"],
  [422, "validation_failed"],
  [429, "rate_limited"],
] as const satisfies readonly (readonly [number, Schemas["ErrorCode"]])[];

/** How often a program may ask; `apidocs.test.ts` compares them with the server's. */
export const DOC_LIMITS = [
  ["key", 300],
  ["ip", 20],
  ["export", 30],
  ["customer", 50],
] as const;

/** The path below the API's address: `/reseller/card-batches/{batchID}`. */
export const shortPath = (d: Pick<Doc, "path">) => d.path.replace(/^\/api\/v1/, "");
export const samplePath = (d: Pick<Doc, "path">) => shortPath(d).replace(/\{(\w+)\}/g, (_, k: string) => SAMPLE_IDS[k] ?? k);

/** A complete program (or command) that makes the request; the key comes from the API_KEY environment variable. */
export function sample(d: Doc, lang: Lang, base: string): string {
  const url = base + samplePath(d);
  const post = d.method === "POST";
  const body = d.body;
  const idem = d.idem ? "order-1042" : "";
  const json = body ? JSON.stringify(body, null, 2) : "";
  const indent = (by: string) => json.replace(/\n/g, "\n" + by);
  switch (lang) {
    case "curl":
      return [
        `curl --max-time 30 ${post ? "-X POST " : ""}"${url}"`,
        `-H "Authorization: Bearer $API_KEY"`,
        idem && `-H "Idempotency-Key: ${idem}"`,
        body && `-H "Content-Type: application/json"`,
        body && `-d '${indent("  ")}'`,
      ]
        .filter(Boolean)
        .join(" \\\n  ");
    case "python":
      return `import os, requests

r = requests.${post ? "post" : "get"}(
    "${url}",
    headers={"Authorization": "Bearer " + os.environ["API_KEY"]${idem ? `,\n             "Idempotency-Key": "${idem}"` : ""}},
${body ? `    json=${indent("    ")},\n` : ""}    timeout=30,
)
if not r.ok:
    raise SystemExit(r.text)
print(r.json()["data"])`;
    case "node":
      return `const r = await fetch("${url}", {
${post ? `  method: "POST",\n` : ""}  headers: {
    Authorization: "Bearer " + process.env.API_KEY,
${idem ? `    "Idempotency-Key": "${idem}",\n` : ""}${body ? `    "Content-Type": "application/json",\n` : ""}  },
${body ? `  body: JSON.stringify(${indent("  ")}),\n` : ""}  signal: AbortSignal.timeout(30_000),
});
if (!r.ok) throw new Error(await r.text());
console.log((await r.json()).data);`;
    case "go":
      return `package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
${body ? '\t"strings"\n' : ""}	"time"
)

func main() {
${body ? `\tbody := strings.NewReader(\`${indent("\t")}\`)\n` : ""}	req, err := http.NewRequest("${d.method}", "${url}", ${body ? "body" : "nil"})
	if err != nil {
		log.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("API_KEY"))
${idem ? `\treq.Header.Set("Idempotency-Key", "${idem}")\n` : ""}${body ? `\treq.Header.Set("Content-Type", "application/json")\n` : ""}
	client := &http.Client{Timeout: 30 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		log.Fatal(err)
	}
	if res.StatusCode >= 400 {
		log.Fatalf("%s: %s", res.Status, answer)
	}
	fmt.Println(string(answer))
}`;
    case "rust":
      return `// cargo add reqwest --features blocking,json
// cargo add serde_json
use std::time::Duration;

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let client = reqwest::blocking::Client::builder()
        .timeout(Duration::from_secs(30))
        .build()?;
    let res = client
        .${post ? "post" : "get"}("${url}")
        .bearer_auth(std::env::var("API_KEY")?)
${idem ? `        .header("Idempotency-Key", "${idem}")\n` : ""}${body ? `        .json(&serde_json::json!(${indent("        ")}))\n` : ""}        .send()?;
    let ok = res.status().is_success();
    let answer: serde_json::Value = res.json()?;
    if !ok {
        return Err(answer["error"].to_string().into());
    }
    println!("{}", answer["data"]);
    Ok(())
}`;
    case "php": {
      const fields = Object.entries(body ?? {}).map(([k, v]) => `    "${k}" => ${JSON.stringify(v)},\n`).join("");
      return `<?php
$ch = curl_init("${url}");
curl_setopt_array($ch, [
  CURLOPT_RETURNTRANSFER => true,
  CURLOPT_TIMEOUT => 30,
${post ? "  CURLOPT_POST => true,\n" : ""}  CURLOPT_HTTPHEADER => [
    "Authorization: Bearer " . getenv("API_KEY"),
${idem ? `    "Idempotency-Key: ${idem}",\n` : ""}${body ? `    "Content-Type: application/json",\n` : ""}  ],
${body ? `  CURLOPT_POSTFIELDS => json_encode([\n${fields}  ]),\n` : post ? `  CURLOPT_POSTFIELDS => "",\n` : ""}]);
$answer = curl_exec($ch);
if ($answer === false || curl_getinfo($ch, CURLINFO_HTTP_CODE) >= 400) {
  exit($answer ?: curl_error($ch));
}
print_r(json_decode($answer, true)["data"]);`;
    }
  }
}
