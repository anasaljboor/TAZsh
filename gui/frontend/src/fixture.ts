// The catalog the frontend tests use (fake names only).
import { create } from "@bufbuild/protobuf";
import { Env, GetCatalogResponseSchema, type GetCatalogResponse } from "./gen/tazsh/v1/catalog_pb";
import { ErrorCode } from "./gen/tazsh/v1/error_pb";

// acme (prod set on acme / prod), homelab, and one host at the top level. Paths come from app/, sorted.
export const fixture: GetCatalogResponse = create(GetCatalogResponseSchema, {
  catalog: {
    groups: [
      { id: "g1", name: "acme", path: "acme" },
      { id: "g2", name: "prod", parentId: "g1", path: "acme / prod", settings: { env: Env.PROD } },
      { id: "g3", name: "staging", parentId: "g1", path: "acme / staging", settings: { env: Env.STAGING } },
      { id: "g4", name: "homelab", path: "homelab", settings: { env: Env.DEV } },
    ],
    hosts: [
      { id: "h1", name: "bastion", address: "192.0.2.10", groupId: "g1", path: "acme / bastion" },
      { id: "h2", name: "db-1", address: "10.0.0.5", groupId: "g2", path: "acme / prod / db-1", tags: ["postgres"] },
      { id: "h3", name: "web-1", address: "10.0.0.6", groupId: "g3", path: "acme / staging / web-1" },
      { id: "h4", name: "pi", address: "pi.example.test", groupId: "g4", path: "homelab / pi" },
      { id: "h5", name: "broken", address: "192.0.2.99", path: "broken" },
    ],
  },
  resolutions: [
    { hostId: "h1", config: {} },
    { hostId: "h2", config: { env: Env.PROD, jumpChain: [{ hostId: "h1", path: "acme / bastion" }] } },
    { hostId: "h3", config: { env: Env.STAGING } },
    { hostId: "h4", config: { env: Env.DEV } },
    { hostId: "h5", error: { code: ErrorCode.INVALID_ARGUMENT, message: "jump host loops" } },
  ],
});
