export type PathConf = {
  fileUploadDirectory?: string;
  fileUploadOriginalName?: string;
  onvifDeviceIP?: string;
  onvifUser?: string;
  onvifPass?: string;
  onvifProfileToken?: string;
  onvifPTZURL?: string;
  name: string;
  source: string;
  sourceOnDemand: boolean;
  rtspTransport: string;
};
export type RuntimePath = {
  name: string;
  online: boolean;
  available: boolean;
  tracks?: string[];
  readers?: unknown[];
  inboundBytes: number;
  outboundBytes: number;
};
export type Channel = {
  pathConfigured: boolean;
  pathConflict: boolean;
  pathConfigName?: string;
  id: string;
  deviceId: string;
  name: string;
  manufacturer: string;
  model: string;
  address: string;
  parentId: string;
  online: boolean;
  ptzType?: number;
  path: string;
};
export type Device = {
  id: string;
  name: string;
  deviceType: string;
  address: string;
  transport: string;
  online: boolean;
  channels: Channel[];
  lastKeepaliveTime?: string;
};
export type GlobalConfig = {
  apiFileUploadDirectory: string;
  apiFileUploadMaxSize: string;
  gb28181: boolean;
  gb28181Address: string;
  gb28181Transports: string[];
  gb28181Serial: string;
  gb28181Realm: string;
  gb28181SIPIP: string;
  gb28181MediaListenIP: string;
  gb28181MediaIP: string;
  gb28181MediaProtocol: string;
  gb28181MediaPortRange: number[];
  gb28181KeepalivePeriod: string;
  gb28181PathTemplate: string;
  httpflv: boolean;
  httpflvAddress: string;
  rtspAddress: string;
  [key: string]: unknown;
};
export type Management = {
  configFile: string;
  persistent: boolean;
  uploadDirectory: string;
  maxUploadSize: number;
};
export type Snapshot = {
  configs: PathConf[];
  paths: RuntimePath[];
  devices: Device[];
  channels: Channel[];
  global: GlobalConfig;
  management: Management;
};
let authorization =
  typeof sessionStorage === "undefined"
    ? ""
    : sessionStorage.getItem("mediamtx.authorization") || "";
export function setAuthorization(value: string) {
  authorization = value;
  if (value) sessionStorage.setItem("mediamtx.authorization", value);
  else sessionStorage.removeItem("mediamtx.authorization");
}
export function authHeaders(): Record<string, string> {
  return authorization ? { Authorization: authorization } : {};
}
export async function request<T>(
  path: string,
  options: RequestInit = {},
): Promise<T> {
  const response = await fetch("/v3" + path, {
    ...options,
    headers: {
      ...authHeaders(),
      ...(options.body ? { "Content-Type": "application/json" } : {}),
      ...options.headers,
    },
    signal: options.signal || AbortSignal.timeout(15000),
    cache: "no-store",
  });
  if (!response.ok) {
    let message = `请求失败 (${response.status})`;
    try {
      const data = await response.json();
      message = data.error || message;
    } catch {
      /* non-JSON response */
    }
    throw new Error(
      response.status === 401
        ? "需要 Control API 权限，请检查连接凭据。"
        : message,
    );
  }
  return (await response.json()) as T;
}
export async function list<T>(path: string) {
  const out: T[] = [];
  let page = 0,
    pageCount = 1;
  do {
    const data = await request<{ items: T[]; pageCount: number }>(
      `${path}?itemsPerPage=100&page=${page}`,
    );
    out.push(...data.items);
    pageCount = data.pageCount;
    page++;
  } while (page < pageCount);
  return out;
}
export async function snapshot(): Promise<Snapshot> {
  const [global, management, configs, paths] = await Promise.all([
    request<GlobalConfig>("/config/global/get"),
    request<Management>("/management/info"),
    list<PathConf>("/config/paths/list"),
    list<RuntimePath>("/paths/list"),
  ]);
  let devices: Device[] = [],
    channels: Channel[] = [];
  if (global.gb28181) {
    [devices, channels] = await Promise.all([
      list<Device>("/gb28181/devices/list"),
      list<Channel>("/gb28181/channels/list"),
    ]);
  }
  return { global, management, configs, paths, devices, channels };
}
export async function apply(change: unknown) {
  return request("/management/apply", {
    method: "POST",
    body: JSON.stringify(change),
  });
}
export function previewURL(name: string) {
  return (
    "/v3/preview/" + name.split("/").map(encodeURIComponent).join("/") + ".flv"
  );
}
export function previewWSURL(name: string) {
  const path = previewURL(name);
  const proto =
    typeof window !== "undefined" && window.location.protocol === "https:"
      ? "wss:"
      : "ws:";
  const host =
    typeof window !== "undefined" ? window.location.host : "localhost";
  const url = `${proto}//${host}${path}`;
  if (!authorization) return url;
  return `${url}?authorization=${encodeURIComponent(authorization)}`;
}
export function fileSource(path: string) {
  if (path.startsWith("file://")) return path;
  if (!path.startsWith("/"))
    throw new Error("请输入服务器上的绝对路径，例如 /data/video.mp4");
  return "file://" + path.split("/").map(encodeURIComponent).join("/");
}
export function hideCredentials(source: string) {
  return source.replace(/(rtsps?:\/\/)[^/@]+@/i, "$1••••@");
}

export function uploadFile(
  name: string,
  file: File,
  onProgress: (percent: number) => void,
  signal: AbortSignal,
): Promise<void> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open(
      "POST",
      "/v3/management/files/upload/" +
        name.split("/").map(encodeURIComponent).join("/"),
    );
    for (const [key, value] of Object.entries(authHeaders()))
      xhr.setRequestHeader(key, value);
    const abort = () => xhr.abort();
    const cleanup = () => signal.removeEventListener("abort", abort);
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable)
        onProgress(Math.min(100, Math.round((e.loaded / e.total) * 100)));
    };
    xhr.onload = () => {
      cleanup();
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve();
        return;
      }
      let message = `上传失败 (${xhr.status})`;
      try {
        message = JSON.parse(xhr.responseText).error || message;
      } catch {
        /* no JSON */
      }
      reject(new Error(message));
    };
    xhr.onerror = () => {
      cleanup();
      reject(new Error("上传连接中断，请检查服务状态或网络。"));
    };
    xhr.onabort = () => {
      cleanup();
      reject(new Error("上传已取消。"));
    };
    if (signal.aborted) {
      reject(new Error("上传已取消。"));
      return;
    }
    signal.addEventListener("abort", abort, { once: true });
    const body = new FormData();
    body.append("file", file);
    xhr.send(body);
  });
}
export function formatBytes(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let n = bytes / 1024,
    i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${n.toFixed(n < 10 ? 1 : 0)} ${units[i]}`;
}

export type ONVIFProbeResult = {
  deviceServiceUrl: string;
  mediaUrl: string;
  ptzUrl: string;
  profileToken: string;
  rtspUrl: string;
  hasPtz: boolean;
};

export async function onvifProbe(params: {
  ip: string;
  user: string;
  pass: string;
}): Promise<ONVIFProbeResult> {
  return request<ONVIFProbeResult>("/onvif/probe", {
    method: "POST",
    body: JSON.stringify(params),
  });
}

export async function onvifPTZ(
  name: string,
  params: {
    command: "up" | "down" | "left" | "right" | "zoomin" | "zoomout" | "stop";
    speed?: number;
  },
): Promise<void> {
  return request(
    "/onvif/ptz/" + name.split("/").map(encodeURIComponent).join("/"),
    {
      method: "POST",
      body: JSON.stringify(params),
    },
  );
}

export async function gb28181PTZ(
  id: string,
  params: {
    command: "up" | "down" | "left" | "right" | "zoomin" | "zoomout" | "stop";
    speed?: number;
  },
): Promise<void> {
  return request(`/gb28181/channels/ptz/${encodeURIComponent(id)}`, {
    method: "POST",
    body: JSON.stringify(params),
  });
}

export interface GB28181RecordItem {
  deviceId: string;
  name: string;
  filePath: string;
  address: string;
  startTime: string;
  endTime: string;
  secrecy: number;
  type: string;
  recorderId?: string;
  fileSize?: string;
}

export interface GB28181RecordList {
  itemCount: number;
  items: GB28181RecordItem[];
}

export async function gb28181ChannelRecords(
  id: string,
  start: string | number,
  end: string | number,
  type = "all",
): Promise<GB28181RecordList> {
  const qs = new URLSearchParams({
    start: String(start),
    end: String(end),
    type,
  });
  return request<GB28181RecordList>(
    `/gb28181/channels/records/${encodeURIComponent(id)}?${qs.toString()}`,
  );
}
