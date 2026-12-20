import { apiURL, runtimeHeaders, runtimeConfig } from "./runtime.js";

export class ApiError extends Error {
  constructor(code, message, status, requestId = "", options = {}) {
    super(message);
    this.name = "ApiError";
    this.code = code;
    this.status = status;
    this.requestId = requestId;
    this.stage = options.stage || "";
    this.details = Array.isArray(options.details) ? options.details : [];
    this.retryable = Boolean(options.retryable);
    this.retryAfterSeconds = Number(options.retry_after_seconds) || 0;
    this.frozen = Boolean(options.frozen);
  }
}

const sessionPath = "/api/v1/auth/session";
let checkingSession;

async function sessionExpired() {
  if (!checkingSession) {
    checkingSession = request(sessionPath)
      .then(() => false)
      .catch((error) => error instanceof ApiError && error.code === "UNAUTHENTICATED")
      .finally(() => { checkingSession = undefined; });
  }
  return checkingSession;
}

export async function request(path, options = {}) {
  const headers = runtimeHeaders(options.headers || {});
  if (options.body !== undefined && !(options.body instanceof FormData) && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  const response = await fetch(apiURL(path), {
    ...options,
    headers,
    credentials: runtimeConfig.proxySession ? "omit" : "same-origin",
  });
  const requestId = response.headers.get("X-Request-ID") || "";
  const contentType = response.headers.get("Content-Type") || "未知";
  // The panel masks anonymous requests with the same plain 404 as a missing
  // route. Never log out a valid session on a missing business resource.
  if (response.status === 404 && !contentType.includes("application/json")) {
    if (path === sessionPath) {
      throw new ApiError("UNAUTHENTICATED", "请先登录", 404, requestId);
    }
    if (path.startsWith("/api/v1/") && path !== "/api/v1/auth/status" &&
        path !== "/api/v1/auth/login" && await sessionExpired()) {
      window.dispatchEvent(new CustomEvent("prism:session-expired"));
      throw new ApiError("UNAUTHENTICATED", "登录已失效，请重新登录", 404, requestId);
    }
    throw new ApiError("NOT_FOUND", "请求的资源不存在", 404, requestId);
  }
  let raw;
  try {
    raw = await response.text();
  } catch (error) {
    throw new ApiError(
      "INVALID_RESPONSE",
      `服务器响应读取失败（HTTP ${response.status || 0}）`,
      response.status,
      requestId,
      { retryable: response.status === 0 || response.status >= 500, details: [error?.message || "响应流读取失败", `Content-Type: ${contentType}`] },
    );
  }
  if (!raw.trim()) {
    throw new ApiError(
      "INVALID_RESPONSE",
      `服务器返回空响应（HTTP ${response.status || 0}）`,
      response.status,
      requestId,
      { retryable: response.status === 0 || response.status >= 500, details: [`Content-Type: ${contentType}`] },
    );
  }
  let payload;
  try {
    payload = JSON.parse(raw);
  } catch (error) {
    const preview = raw.trim().replace(/\s+/g, " ").slice(0, 1000);
    throw new ApiError(
      "INVALID_RESPONSE",
      `服务器返回了无法识别的响应（HTTP ${response.status || 0}）`,
      response.status,
      requestId,
      {
        retryable: response.status === 0 || response.status >= 500,
        details: [`Content-Type: ${contentType}`, `响应片段: ${preview}`, error?.message || "JSON 解析失败"],
      },
    );
  }
  if (!payload || typeof payload !== "object" || Array.isArray(payload) || typeof payload.success !== "boolean") {
    const preview = raw.trim().replace(/\s+/g, " ").slice(0, 1000);
    throw new ApiError(
      "INVALID_RESPONSE",
      `服务器返回的 JSON 结构无效（HTTP ${response.status || 0}）`,
      response.status,
      requestId,
      { retryable: response.status === 0 || response.status >= 500, details: [`Content-Type: ${contentType}`, `响应片段: ${preview}`] },
    );
  }
  if (!response.ok || !payload.success) {
    const error = payload.error || {};
    const apiError = new ApiError(
      error.code || "REQUEST_FAILED",
      error.message || "请求失败",
      response.status,
      payload.request_id || requestId,
      error,
    );
    apiError.data = payload.data;
    if (response.status === 401) {
      window.dispatchEvent(new CustomEvent("prism:session-expired"));
    }
    throw apiError;
  }
  return payload.data;
}
