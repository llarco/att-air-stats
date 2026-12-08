import { createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { MonitoringService } from "../gen/monitoring/v1/monitoring_pb";

/**
 * Derive ConnectRPC baseUrl from the current mount path so the app works
 * identically when served at "/" or under a reverse-proxy prefix like "/home-network/".
 */
function resolveBaseUrl(): string {
  if (typeof window === "undefined") return "/";
  const p = window.location.pathname;
  if (p === "/" || p === "") return "/";
  return p.endsWith("/") ? p : `${p}/`;
}

const transport = createConnectTransport({
  baseUrl: resolveBaseUrl(),
  useBinaryFormat: true,
});

export const monitoringClient = createClient(MonitoringService, transport);
