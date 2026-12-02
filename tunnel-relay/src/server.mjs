// bothouse tunnel relay (#2314 phase 1): host enrolment + opaque forwarding.
//
// Structure adapted from Kooyu services/relay/src/server.mjs
// (https://github.com/sh2001sh/Kooyu, commit e33137b, MIT License,
// Copyright (c) Kooyu contributors). Account gateway, mailbox, push and
// preview parts were dropped: this relay has no accounts and only forwards
// ciphertext between two bothouse machines.
//
// The relay never parses request or response bodies. It knows hostIds, IPs,
// timings and byte counts, nothing else.
//
// Every default number below is 沿用 (carried over) from Kooyu server.mjs@e33137b,
// as #2314 SPEC says "默认数值参考 Kooyu"; the source line is noted next to it.
// All are overridable via env in main.mjs.
import { createServer, STATUS_CODES } from "node:http";
import { readFileSync } from "node:fs";
import { createHash, createPublicKey, randomBytes, randomUUID, timingSafeEqual, verify } from "node:crypto";
import { isIP, SocketAddress } from "node:net";
import { WebSocketServer, WebSocket } from "ws";
import { readDesktopFrame, verifyDesktopRegistration } from "./host-registration.mjs";

const ID = "[a-f0-9]{64}";
const CHALLENGE_PREFIX = "bothouse-tunnel-relay-v1:";
const DESKTOP_ROUTE = new RegExp("^/h/(" + ID + ")/(key|t)$");
const BASE64URL = /^(?:[A-Za-z0-9_-]{4})*(?:[A-Za-z0-9_-][AQgw]|[A-Za-z0-9_-]{2}[AEIMQUYcgkosw048])?$/;

function canonicalIp(address) {
  switch (isIP(address)) {
    case 4: return address;
    case 6: return new SocketAddress({ address, family: "ipv6" }).address.replace(/^::ffff:/, "");
    default: return undefined;
  }
}

function isDesktopResponseRecord(record) {
  return record &&
    typeof record.responseId === "string" && record.responseId.length === 22 && BASE64URL.test(record.responseId) &&
    Number.isInteger(record.seq) && record.seq >= 0 && record.seq <= 0xffffffff &&
    typeof record.sealed === "string" && record.sealed.length >= 23 && record.sealed.length <= 87404 &&
    BASE64URL.test(record.sealed);
}

function rejectUpgrade(socket, status, code, retryAfter) {
  const body = JSON.stringify({ code });
  const headers = [
    `HTTP/1.1 ${status} ${STATUS_CODES[status]}`,
    "Connection: close",
    "Content-Type: application/json",
    "Cache-Control: no-store",
    `Content-Length: ${Buffer.byteLength(body)}`,
  ];
  if (retryAfter) headers.push(`Retry-After: ${retryAfter}`);
  socket.once("error", () => socket.destroy());
  socket.once("finish", () => socket.destroy());
  socket.end([...headers, "", body].join("\r\n"));
}

export function createRelay({
  desktop = false,
  maxHosts = 1000, // 沿用 Kooyu server.mjs#L40
  maxPending = desktop ? 256 : 2048,
  maxPerHost = desktop ? 16 : 128,
  maxBody = 1024 * 1024, // 沿用 Kooyu server.mjs#L10 MAX_BODY
  maxPendingResponseBytes = 1024 * 1024,
  firstRecordTimeoutMs = 30000,
  authTimeoutMs = 10000, // SPEC #2314 1.2「超过 10 秒没认证就断」，沿用 Kooyu server.mjs#L437
  heartbeatMs = 20000, // 沿用 Kooyu server.mjs#L452
  requestTimeoutMs = 120000, // 沿用 Kooyu server.mjs#L154
  httpPerMinute = desktop ? 120 : 600,
  upgradesPerMinute = 30, // 沿用 Kooyu server.mjs#L425
  admissionCode = "",
  admission,
  // #2186: the relay only introduces a phone to its home computer (one small offer/answer each
  // way); chat then runs phone <-> computer directly. Forwarding whole requests (/t) stays off
  // unless asked for, so this server never carries anyone's chat.
  forward = false,
  // 实测（#2186 本机 Chrome）手机一份带全部候选地址的 offer 1181 字节；16 KiB 给多网卡、多 IPv6 地址留十几倍。
  signalMaxBody = 16 * 1024,
  phonePage = readFileSync(new URL("../public/m.html", import.meta.url)),
  trustProxy = false,
  trustedProxyIps = [],
  log = () => {},
} = {}) {
  const maxBuffer = 4 * maxBody; // 沿用 Kooyu server.mjs#L11 MAX_BUFFER
  const trustedPeers = new Set(trustedProxyIps.map(address => {
    const ip = canonicalIp(address);
    if (!ip) throw new Error("RELAY_TRUSTED_PROXY_IPS must contain IP addresses");
    return ip;
  }));
  const hosts = new Map(),
    pending = new Map(),
    rates = new Map();
  // Desktop host messages have their own record limit, independent of the
  // visitor's POST size. Allow room for the record's JSON framing.
  const wss = new WebSocketServer({
    noServer: true,
    maxPayload: desktop ? 90 * 1024 : 2 * maxBody,
    perMessageDeflate: false,
  });
  if (desktop) wss.on("wsClientError", (_error, socket) => rejectUpgrade(socket, 400, "invalid_upgrade"));
  let closing = false;

  const json = (res, status, body) => {
    if (res.destroyed) return;
    if (res.headersSent) return void res.destroy();
    res.writeHead(status, { "content-type": "application/json", "cache-control": "no-store" });
    res.end(JSON.stringify(body));
  };
  const fail = (res, status, code) => json(res, status, { error: code });
  const desktopFail = (res, status, code, retryAfter) => {
    if (!res.destroyed && !res.headersSent && typeof retryAfter === "number") {
      res.setHeader("retry-after", retryAfter);
    }
    return json(res, status, { code });
  };
  const failAdmission = (res, { code, retryAfter }) =>
    desktopFail(res, code === "host_blocked" ? 403 : 429, code, retryAfter);
  const send = (ws, value) => {
    if (ws.readyState !== WebSocket.OPEN) return false;
    if (value.type !== "cancel" && ws.bufferedAmount > maxBuffer) return false;
    ws.send(JSON.stringify(value));
    return true;
  };
  const clientIp = (req) => {
    const peer = req.socket.remoteAddress;
    const forwarded = req.headers["x-forwarded-for"];
    if (!desktop) {
      return trustProxy ? String(forwarded ?? peer).split(",").at(-1).trim() : peer;
    }
    const ip = canonicalIp(peer) ?? peer;
    if (!trustedPeers.has(ip) || !forwarded) return ip;
    return canonicalIp(String(forwarded).split(",").at(-1).trim()) ?? ip;
  };
  const limited = (req, kind, limit) => {
    const key = kind + ":" + clientIp(req),
      now = Date.now();
    let entry = rates.get(key);
    if (!entry || now >= entry.until) {
      if (rates.size >= 20000 && !entry) return true; // The table is full and has no retry time for this IP.
      rates.set(key, (entry = { count: 0, until: now + 60000 })); // 沿用 Kooyu server.mjs#L132（一分钟窗口）
    }
    return ++entry.count > limit ? Math.ceil((entry.until - now) / 1000) : 0;
  };
  const sameText = (a, b) => typeof a === "string" && Buffer.byteLength(a) === Buffer.byteLength(b) && timingSafeEqual(Buffer.from(a), Buffer.from(b));
  const release = (id, cancel = false) => {
    const p = pending.get(id);
    if (!p) return;
    pending.delete(id);
    p.host.requests.delete(id);
    clearTimeout(p.timer);
    if (cancel) send(p.host.ws, { type: "cancel", id });
  };
  const touch = (id) => {
    const p = pending.get(id);
    if (!p) return;
    clearTimeout(p.timer);
    p.timer = setTimeout(() => {
      release(id, true);
      fail(p.res, 504, "RELAY_TIMEOUT");
    }, requestTimeoutMs);
    p.timer.unref();
  };
  const dropHost = (host, blocked = false) => {
    if (hosts.get(host.id) === host) hosts.delete(host.id);
    for (const id of host.requests) {
      const p = pending.get(id);
      release(id);
      if (p) {
        if (desktop) desktopFail(p.res, blocked ? 403 : 503, blocked ? "host_blocked" : "host_offline");
        else fail(p.res, 503, "HOST_OFFLINE");
      }
    }
  };

  const handleDesktopResponse = (host, message) => {
    const { type, id, record, code } = message;
    const p = pending.get(id);
    if (!p || p.host !== host) return;
    const { res } = p;
    if (res.destroyed) return release(id, true);

    if (type === "done" || type === "abort") {
      release(id);
      if (type === "done" && res.headersSent) return res.end();
      if (type === "abort" && code === "invalid_envelope") return desktopFail(res, 400, "invalid_envelope");
      return desktopFail(res, 502, "host_error");
    }
    if (type !== "chunk" || !isDesktopResponseRecord(record)) {
      release(id, true);
      return desktopFail(res, 502, "host_error");
    }

    const line = JSON.stringify(record) + "\n";
    const bytes = Buffer.byteLength(line);
    if (res.writableLength + bytes > maxPendingResponseBytes) {
      release(id, true);
      return desktopFail(res, 502, "host_error");
    }
    const denial = admission?.charge(host.id, bytes);
    if (denial) {
      release(id, true);
      return failAdmission(res, denial);
    }
    if (!res.headersSent) {
      clearTimeout(p.timer);
      res.writeHead(200, {
        "content-type": "application/x-ndjson",
        "cache-control": "no-store, no-transform",
        "x-accel-buffering": "no",
      });
    }
    res.write(line);
  };

  const server = createServer(async (req, res) => {
    res.setHeader("x-content-type-options", "nosniff");
    res.setHeader("referrer-policy", "no-referrer");
    res.setHeader("cache-control", "no-store");
    try {
      if (closing) {
        if (desktop) return desktopFail(res, 503, "host_offline");
        return fail(res, 503, "RELAY_RESTARTING");
      }
      const url = new URL(req.url, "http://relay.invalid");
      if (desktop) {
        if (url.pathname === "/healthz" || url.pathname === "/v1/host") {
          if (req.method !== "GET") {
            res.setHeader("allow", "GET");
            return desktopFail(res, 405, "method_not_allowed");
          }
          if (url.pathname === "/healthz") return res.writeHead(200).end();
          return desktopFail(res, 400, "invalid_upgrade");
        }
        const route = DESKTOP_ROUTE.exec(url.pathname);
        if (!route || (route[2] === "t" && !forward)) return desktopFail(res, 404, "not_found");
        const [, hostId, endpoint] = route;
        const method = endpoint === "key" ? "GET" : "POST";
        if (req.method !== method) {
          res.setHeader("allow", method);
          return desktopFail(res, 405, "method_not_allowed");
        }
        const retryAfter = limited(req, "http", httpPerMinute);
        if (retryAfter) return desktopFail(res, 429, "rate_limited", retryAfter);
        if (admission?.isBlocked(hostId)) return desktopFail(res, 403, "host_blocked");
        const host = hosts.get(hostId);
        if (!host || host.ws.readyState !== WebSocket.OPEN) return desktopFail(res, 503, "host_offline");
        if (endpoint === "key") return json(res, 200, host.keys);

        const mediaType = req.headers["content-type"]?.split(";", 1)[0].trim().toLowerCase();
        if (mediaType !== "application/json") return desktopFail(res, 415, "unsupported_media_type");
        if (host.requests.size >= maxPerHost || pending.size >= maxPending) return desktopFail(res, 429, "rate_limited");
        const rejectLargeBody = () => {
          res.setHeader("connection", "close");
          req.resume();
          return desktopFail(res, 413, "request_too_large");
        };
        if (Number(req.headers["content-length"]) > maxBody) return rejectLargeBody();
        const chunks = [];
        let size = 0;
        for await (const chunk of req.iterator({ destroyOnReturn: false })) {
          size += chunk.length;
          if (size > maxBody) return rejectLargeBody();
          chunks.push(chunk);
        }
        if (res.destroyed) return;
        if (hosts.get(hostId) !== host || host.ws.readyState !== WebSocket.OPEN) {
          return desktopFail(res, 503, "host_offline");
        }
        if (host.requests.size >= maxPerHost || pending.size >= maxPending) return desktopFail(res, 429, "rate_limited");

        if (host.ws.bufferedAmount > maxBuffer) return desktopFail(res, 429, "rate_limited");
        const denial = admission?.charge(hostId, size);
        if (denial) return failAdmission(res, denial);

        let id;
        do {
          id = randomBytes(16).toString("base64url");
        } while (pending.has(id));
        const timer = setTimeout(() => {
          release(id, true);
          desktopFail(res, 504, "host_timeout");
        }, firstRecordTimeoutMs);
        timer.unref();
        pending.set(id, { host, res, timer });
        host.requests.add(id);
        res.on("close", () => release(id, true));
        const payload = Buffer.concat(chunks, size).toString("base64url");
        if (!send(host.ws, { type: "request", id, payload })) {
          release(id);
          if (host.ws.readyState !== WebSocket.OPEN) return desktopFail(res, 503, "host_offline");
          return desktopFail(res, 429, "rate_limited");
        }
        log("forward", { hostId, bytes: size });
        return;
      }
      if (url.pathname === "/healthz" && req.method === "GET")
        return json(res, 200, { service: "bothouse-tunnel-relay", status: "ok", version: 1, hosts: hosts.size });
      if (limited(req, "http", httpPerMinute)) return fail(res, 429, "RATE_LIMITED");

      const key = new RegExp("^/h/(" + ID + ")/key$").exec(url.pathname);
      if (key && req.method === "GET") {
        const host = hosts.get(key[1]);
        if (!host) return fail(res, 503, "HOST_OFFLINE");
        return json(res, 200, { hostId: host.id, publicKey: host.publicKey, ...host.extra });
      }

      if ((url.pathname === "/m" || url.pathname === "/m/") && req.method === "GET") {
        res.writeHead(200, {
          "content-type": "text/html; charset=utf-8",
          "content-security-policy": "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; connect-src 'self'; frame-src 'self' about:; base-uri 'none'; form-action 'none'",
        });
        return res.end(phonePage);
      }

      const signal = new RegExp("^/h/(" + ID + ")/signal$").exec(url.pathname);
      if (signal) {
        if (req.method !== "POST") return fail(res, 405, "INVALID_METHOD");
        const host = hosts.get(signal[1]);
        if (!host) return fail(res, 503, "HOST_OFFLINE");
        if (host.requests.size >= maxPerHost || pending.size >= maxPending) return fail(res, 429, "RELAY_BUSY");
        if (Number(req.headers["content-length"] ?? 0) > signalMaxBody) return fail(res, 413, "TOO_LARGE");
        const chunks = [];
        let size = 0;
        for await (const chunk of req) {
          size += chunk.length;
          if (size > signalMaxBody) return fail(res, 413, "TOO_LARGE");
          chunks.push(chunk);
        }
        if (hosts.get(signal[1]) !== host) return fail(res, 503, "HOST_OFFLINE");
        if (host.requests.size >= maxPerHost || pending.size >= maxPending) return fail(res, 429, "RELAY_BUSY");
        const id = randomUUID();
        const timer = setTimeout(() => {
          // #2186 审稿 8: tell the computer to stop waiting on this one too.
          release(id, true);
          fail(res, 504, "RELAY_TIMEOUT");
        }, requestTimeoutMs);
        timer.unref();
        pending.set(id, { host, res, timer, started: false, signal: true });
        host.requests.add(id);
        res.on("close", () => release(id, true));
        if (!send(host.ws, { type: "signal", id, body: Buffer.concat(chunks).toString("base64") })) {
          release(id);
          // #2186 审稿 8: same as /t — a computer that just dropped is "offline", not "busy".
          const open = host.ws.readyState === WebSocket.OPEN;
          return fail(res, open ? 429 : 503, open ? "RELAY_BUSY" : "HOST_OFFLINE");
        }
        log("signal", { hostId: host.id, bytes: size });
        return;
      }

      const tunnel = forward ? new RegExp("^/h/(" + ID + ")/t$").exec(url.pathname) : null;
      if (!tunnel) return fail(res, 404, "NOT_FOUND");
      if (req.method !== "POST") return fail(res, 405, "INVALID_METHOD");
      const host = hosts.get(tunnel[1]);
      if (!host) return fail(res, 503, "HOST_OFFLINE");
      if (host.requests.size >= maxPerHost || pending.size >= maxPending) return fail(res, 429, "RELAY_BUSY");
      if (Number(req.headers["content-length"] ?? 0) > maxBody) return fail(res, 413, "TOO_LARGE");
      const chunks = [];
      let size = 0;
      for await (const chunk of req) {
        size += chunk.length;
        if (size > maxBody) return fail(res, 413, "TOO_LARGE");
        chunks.push(chunk);
      }
      if (hosts.get(tunnel[1]) !== host) return fail(res, 503, "HOST_OFFLINE");
      if (host.requests.size >= maxPerHost || pending.size >= maxPending) return fail(res, 429, "RELAY_BUSY");
      const id = randomUUID();
      pending.set(id, { host, res, timer: undefined, started: false });
      host.requests.add(id);
      touch(id);
      res.on("close", () => release(id, true));
      if (!send(host.ws, { type: "request", id, body: Buffer.concat(chunks).toString("base64") })) {
        release(id);
        const open = host.ws.readyState === WebSocket.OPEN;
        return fail(res, open ? 429 : 503, open ? "RELAY_BUSY" : "HOST_OFFLINE");
      }
      log("forward", { hostId: host.id, bytes: size });
    } catch {
      if (desktop) return desktopFail(res, 502, "host_error");
      fail(res, 400, "INVALID_REQUEST");
    }
  });
  server.headersTimeout = 15000; // 沿用 Kooyu server.mjs#L381
  server.requestTimeout = 30000; // 沿用 Kooyu server.mjs#L382

  server.on("upgrade", (req, socket, head) => {
    if (desktop) {
      if (closing) return rejectUpgrade(socket, 503, "host_offline");
      if (req.url !== "/v1/host") return rejectUpgrade(socket, 404, "not_found");
      if (req.headers.origin !== undefined) return rejectUpgrade(socket, 403, "origin_forbidden");
      const retryAfter = limited(req, "upgrade", upgradesPerMinute);
      if (retryAfter || wss.clients.size >= maxHosts + 32) {
        return rejectUpgrade(socket, 429, "rate_limited", retryAfter === true ? 60 : retryAfter);
      }
    } else if (
      closing ||
      req.url !== "/v1/host" ||
      req.headers.origin ||
      wss.clients.size >= maxHosts + 32 || // 沿用 Kooyu server.mjs#L424
      limited(req, "upgrade", upgradesPerMinute)
    ) {
      socket.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n");
      return;
    }
    wss.handleUpgrade(req, socket, head, (ws) => {
      const nonce = randomBytes(32).toString("base64url"); // 沿用 Kooyu server.mjs#L433
      const challenge = desktop ? nonce : CHALLENGE_PREFIX + nonce;
      const reject = (code, retryAfter) => {
        send(ws, { type: "reject", code, retryAfter });
        ws.close(1008, code);
      };
      let host,
        alive = true;
      const timer = setTimeout(() => {
        if (desktop) reject("registration_timeout");
        else ws.close(1008, "Authentication timeout");
      }, authTimeoutMs);
      timer.unref();
      ws.on("error", () => {});
      ws.on("pong", () => (alive = true));
      const heartbeat = setInterval(() => {
        if (ws.readyState !== WebSocket.OPEN) return;
        if (desktop && host && admission?.isBlocked(host.id)) {
          dropHost(host, true);
          return ws.close(1008, "host_blocked");
        }
        if (!alive) return ws.terminate();
        alive = false;
        ws.ping();
      }, heartbeatMs);
      heartbeat.unref();
      send(ws, desktop ? { type: "challenge", v: 1, challenge } : { type: "challenge", challenge, version: 1 });
      ws.on("message", (raw, binary) => {
        if (ws.readyState !== WebSocket.OPEN) return;
        try {
          if (binary) throw new Error("binary frames not supported in v1");
          if (desktop) {
            const m = readDesktopFrame(raw);
            if (host) {
              if (m.type === "register") ws.close(1008, "Duplicate registration");
              else handleDesktopResponse(host, m);
              return;
            }
            if (m.type === "register" && Number.isInteger(m.v) && m.v !== 1) return reject("unsupported_version");
            const { id, keys } = verifyDesktopRegistration(m, challenge);
            const old = hosts.get(id);
            if (admission) {
              const denial = admission.register({ hostId: id, ip: clientIp(req), admissionCode: m.admissionCode });
              if (denial) return reject(denial.code, denial.retryAfter);
            } else {
              if (admissionCode && !sameText(m.admissionCode, admissionCode)) return reject("admission_denied");
              if (!old && hosts.size >= maxHosts) return reject("quota_exceeded");
            }

            clearTimeout(timer);
            host = { id, keys, ws, requests: new Set() };
            hosts.set(id, host);
            if (old) {
              old.ws.close(1000, "Replaced");
              dropHost(old);
            }
            send(ws, { type: "ready", v: 1, hostId: id });
            log("host-ready", { hostId: id });
            return;
          }
          const m = JSON.parse(raw.toString());
          if (!host) {
            if (
              m.type !== "authenticate" ||
              typeof m.publicKey !== "string" ||
              m.publicKey.length > 256 || // 沿用 Kooyu server.mjs#L477
              typeof m.signature !== "string" ||
              m.signature.length > 128 // 沿用 Kooyu server.mjs#L479
            )
              throw new Error("Invalid identity");
            if (admissionCode && !sameText(m.admission, admissionCode)) return ws.close(4403, "Admission code required");
            const der = Buffer.from(m.publicKey, "base64"),
              pub = createPublicKey({ key: der, format: "der", type: "spki" });
            if (pub.asymmetricKeyType !== "ed25519" || !verify(null, Buffer.from(challenge), pub, Buffer.from(m.signature, "base64")))
              throw new Error("Invalid signature");
            const id = createHash("sha256").update(der).digest("hex");
            // #2186 审稿 8：同一台电脑（已验签）换网或睡醒重连时，旧连接可能还半开着，新的顶掉旧的。
            const old = hosts.get(id);
            if (old !== undefined) old.ws.terminate();
            else if (hosts.size >= maxHosts) return ws.close(1013, "Already connected or capacity reached");
            // Optional host-signed encryption key, passed through untouched for GET /h/<id>/key.
            // 长度上限沿用上面 publicKey / signature 的上限。
            const extra = {};
            if (typeof m.encKey === "string" && m.encKey.length <= 256) extra.encKey = m.encKey;
            if (typeof m.encKeySig === "string" && m.encKeySig.length <= 128) extra.encKeySig = m.encKeySig;
            clearTimeout(timer);
            host = { id, ws, publicKey: m.publicKey, extra, requests: new Set() };
            hosts.set(id, host);
            send(ws, { type: "ready", hostId: id });
            log("host-ready", { hostId: id });
            return;
          }
          const p = pending.get(m.id);
          if (!p || p.host !== host) return;
          if (p.signal) {
            if (m.type !== "signal-reply" || typeof m.body !== "string" || m.body.length > 2 * signalMaxBody) throw new Error("Invalid signal reply");
            release(m.id);
            if (p.res.destroyed || p.res.headersSent) return;
            p.res.writeHead(200, { "content-type": "application/octet-stream" });
            p.res.end(Buffer.from(m.body, "base64"));
            return;
          }
          touch(m.id);
          if (m.type === "head") {
            // HTTP 状态码范围，沿用 Kooyu server.mjs#L555-L557
            if (p.started || !Number.isInteger(m.status) || m.status < 200 || m.status > 599) throw new Error("Invalid head");
            p.started = true;
            p.res.setHeader("content-type", "application/octet-stream");
            p.res.setHeader("x-accel-buffering", "no");
            p.res.writeHead(m.status);
            p.res.flushHeaders();
          } else if (m.type === "chunk") {
            // 单块上限沿用 WebSocket maxPayload（2 * maxBody）
            if (!p.started || typeof m.data !== "string" || m.data.length > 2 * maxBody) throw new Error("Invalid chunk");
            if (p.res.writableLength > maxBody) { // 沿用 Kooyu server.mjs#L592
              release(m.id, true);
              return void p.res.destroy();
            }
            p.res.write(Buffer.from(m.data, "base64"));
          } else if (m.type === "end") {
            release(m.id);
            p.res.end();
          } else if (m.type === "error") {
            release(m.id);
            fail(p.res, 502, "HOST_REQUEST_FAILED");
          } else throw new Error("Invalid frame");
        } catch {
          if (desktop && !host) reject("invalid_registration");
          else ws.close(1008, "Invalid protocol");
        }
      });
      ws.on("close", () => {
        clearTimeout(timer);
        clearInterval(heartbeat);
        if (host) {
          dropHost(host);
          log("host-gone", { hostId: host.id });
        }
      });
    });
  });

  // 每分钟清一次限流表，沿用 Kooyu server.mjs#L622-L627
  const prune = setInterval(() => {
    for (const [k, v] of rates) if (v.until <= Date.now()) rates.delete(k);
  }, 60000);
  prune.unref();

  return {
    server,
    hosts,
    async close() {
      closing = true;
      clearInterval(prune);
      for (const ws of wss.clients) ws.terminate();
      for (const id of [...pending.keys()]) {
        const p = pending.get(id);
        release(id);
        p.res.destroy();
      }
      await new Promise((done) => {
        server.close(done);
        server.closeAllConnections();
      });
      wss.close();
    },
  };
}
