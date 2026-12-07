import type {
  Connection,
  DelayResult,
  LogLevel,
  LogsResponse,
  Mode,
  ProxyGroup,
  Session,
  Status,
} from "./types";

let csrf = "";
let unauthorizedHandler: (() => void) | null = null;

export interface ConditionalResult<T> {
  unchanged: boolean;
  data: T;
}

const etagCache = new Map<string, { etag: string; data: unknown }>();

export function clearApiCache(prefix?: string) {
  if (!prefix) {
    etagCache.clear();
    return;
  }
  for (const key of etagCache.keys()) {
    if (key.startsWith(prefix)) etagCache.delete(key);
  }
}

export class ApiError extends Error {
  status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export function setCsrf(value: string) {
  csrf = value;
}

export function onUnauthorized(handler: (() => void) | null) {
  unauthorizedHandler = handler;
}

interface RequestOptions {
  method?: string;
  body?: unknown;
  notifyUnauthorized?: boolean;
}

async function parseBody(response: Response): Promise<unknown> {
  if (response.status === 204) return undefined;
  const text = await response.text();
  if (!text) return undefined;
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (options.body !== undefined) headers["Content-Type"] = "application/json";
  if (options.method && options.method !== "GET" && csrf) headers["X-CSRF-Token"] = csrf;
  const response = await fetch(path, {
    method: options.method ?? "GET",
    headers,
    body: options.body === undefined ? undefined : JSON.stringify(options.body),
    credentials: "same-origin",
    cache: "no-store",
  });
  if (response.status === 401) {
    etagCache.clear();
    if (options.notifyUnauthorized !== false) unauthorizedHandler?.();
    throw new ApiError("unauthorized", 401);
  }
  const data = await parseBody(response);
  if (!response.ok) {
    const message =
      data && typeof data === "object" && "error" in data && typeof data.error === "string"
        ? data.error
        : `HTTP ${response.status}`;
    throw new ApiError(message, response.status);
  }
  return data as T;
}

async function requestConditional<T>(path: string): Promise<ConditionalResult<T>> {
  const headers: Record<string, string> = { Accept: "application/json" };
  const cached = etagCache.get(path);
  if (cached) headers["If-None-Match"] = cached.etag;
  const response = await fetch(path, {
    method: "GET",
    headers,
    credentials: "same-origin",
    cache: "no-store",
  });
  if (response.status === 401) {
    etagCache.clear();
    unauthorizedHandler?.();
    throw new ApiError("unauthorized", 401);
  }
  if (response.status === 304 && cached) {
    const etag = response.headers.get("ETag");
    if (etag) cached.etag = etag;
    return { unchanged: true, data: cached.data as T };
  }
  const data = await parseBody(response);
  if (!response.ok) {
    const message =
      data && typeof data === "object" && "error" in data && typeof data.error === "string"
        ? data.error
        : `HTTP ${response.status}`;
    throw new ApiError(message, response.status);
  }
  const etag = response.headers.get("ETag");
  if (etag) {
    if (path.startsWith("/api/logs")) clearApiCache("/api/logs");
    etagCache.set(path, { etag, data });
  }
  return { unchanged: false, data: data as T };
}

async function loginRequest(token: string): Promise<Session> {
  const response = await fetch("/api/login", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ token }),
    credentials: "same-origin",
    cache: "no-store",
  });
  const data = await parseBody(response);
  if (response.status === 401) throw new ApiError("invalid token", 401);
  if (response.status === 429) throw new ApiError("too many attempts", 429);
  if (!response.ok) {
    const message =
      data && typeof data === "object" && "error" in data && typeof data.error === "string"
        ? data.error
        : `HTTP ${response.status}`;
    throw new ApiError(message, response.status);
  }
  return data as Session;
}

export async function loadI18n(): Promise<Record<string, string>> {
  try {
    const response = await fetch("/api/i18n", { cache: "no-store" });
    if (!response.ok) return {};
    return (await response.json()) as Record<string, string>;
  } catch {
    return {};
  }
}

export async function getSession(): Promise<Session | null> {
  try {
    return await request<Session>("/api/session", { notifyUnauthorized: false });
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) return null;
    throw error;
  }
}

export const api = {
  login: loginRequest,
  session: () => request<Session>("/api/session", { notifyUnauthorized: false }),
  logout: async () => {
    try {
      await request<void>("/api/logout", { method: "POST", body: {} });
    } finally {
      clearApiCache();
    }
  },
  status: () => request<Status>("/api/status"),
  groups: () => requestConditional<{ groups: ProxyGroup[] }>("/api/groups"),
  select: async (group: string, member: string) => {
    const res = await request<{ ok: boolean }>("/api/select", { method: "POST", body: { group, member } });
    clearApiCache("/api/groups");
    return res;
  },
  mode: async (mode: Mode) => {
    const res = await request<{ ok: boolean }>("/api/mode", { method: "POST", body: { mode } });
    clearApiCache("/api/groups");
    return res;
  },
  systemProxy: (on: boolean) =>
    request<{ ok: boolean }>("/api/system-proxy", { method: "POST", body: { on } }),
  tun: (on: boolean) => request<{ ok: boolean }>("/api/tun", { method: "POST", body: { on } }),
  connections: () => requestConditional<{ connections: Connection[] }>("/api/connections?limit=500"),
  closeConnection: async (id: string) => {
    await request<void>(`/api/connections/${encodeURIComponent(id)}`, { method: "DELETE" });
    clearApiCache("/api/connections");
  },
  closeAllConnections: async () => {
    await request<void>("/api/connections", { method: "DELETE" });
    clearApiCache("/api/connections");
  },
  logs: (level: LogLevel, after?: number) => {
    const suffix = after !== undefined && after > 0 ? `&after=${after}` : "";
    return requestConditional<LogsResponse>(`/api/logs?level=${level}&limit=300${suffix}`);
  },
  clearLogs: async () => {
    await request<void>("/api/logs", { method: "DELETE" });
    clearApiCache("/api/logs");
  },
  delay: async (group: string, names: string[]) => {
    const res = await request<{ results: Record<string, DelayResult> }>("/api/delay", {
      method: "POST",
      body: { group, names },
    });
    clearApiCache("/api/groups");
    return res;
  },
};
