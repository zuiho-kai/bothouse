import { createHash, createPublicKey, verify } from "node:crypto";

export function readDesktopFrame(raw) {
  const text = raw.toString("utf8");
  const frame = JSON.parse(text);
  if (!frame || typeof frame !== "object" || Array.isArray(frame)) throw new Error("Expected a JSON object");

  // JSON.parse accepts duplicate names. Scan the already validated tokens,
  // decoding names so escaped spellings of the same name also collide.
  const objects = [];
  for (const [token, string, colon] of text.matchAll(/("(?:[^"\\]|\\.)*")(\s*:)?|[{}]/g)) {
    if (token === "{") objects.push(new Set());
    else if (token === "}") objects.pop();
    else if (colon) {
      const members = objects.at(-1);
      const name = JSON.parse(string);
      if (members.has(name)) throw new Error("Duplicate JSON member");
      members.add(name);
    }
  }
  return frame;
}

function decode(value, size) {
  if (typeof value !== "string" || value.length !== Math.ceil(size * 4 / 3)) throw new Error("Invalid byte field");
  const bytes = Buffer.from(value, "base64url");
  if (bytes.length !== size || bytes.toString("base64url") !== value) throw new Error("Invalid byte encoding");
  return bytes;
}

export function verifyDesktopRegistration(frame, challenge) {
  const { type, v, identityKey, encryptionKey, keySignature, challengeSignature, admissionCode } = frame;
  if (type !== "register" || v !== 1 || (admissionCode !== undefined && typeof admissionCode !== "string")) {
    throw new Error("Invalid registration fields");
  }

  const identity = decode(identityKey, 32);
  decode(encryptionKey, 32);
  const keyProof = decode(keySignature, 64);
  const challengeProof = decode(challengeSignature, 64);
  const publicKey = createPublicKey({ key: { kty: "OKP", crv: "Ed25519", x: identityKey }, format: "jwk" });
  const keyMessage = Buffer.from(`bothouse-tunnel-v1/key\n${encryptionKey}`);
  const challengeMessage = Buffer.from(`bothouse-tunnel-v1/register\n${challenge}\n${identityKey}\n${encryptionKey}`);
  if (!verify(null, keyMessage, publicKey, keyProof) || !verify(null, challengeMessage, publicKey, challengeProof)) {
    throw new Error("Invalid registration signature");
  }

  return {
    id: createHash("sha256").update(identity).digest("hex"),
    keys: { v, identityKey, encryptionKey, keySignature },
  };
}
