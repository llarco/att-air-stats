import { createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { MonitoringService } from "../gen/monitoring/v1/monitoring_pb";

const transport = createConnectTransport({
  baseUrl: "/",
  useBinaryFormat: true,
});

export const monitoringClient = createClient(MonitoringService, transport);
