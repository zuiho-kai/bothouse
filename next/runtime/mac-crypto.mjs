// Only the two operations used to identify native jobs and events.
export const randomUUID = () => globalThis.nativeUUID()
export function createHash(algorithm) {
  if (algorithm !== 'sha256') throw new Error('Expected SHA-256')
  return { update: text => ({
    digest(encoding) {
      if (encoding !== 'hex') throw new Error('Expected a hexadecimal digest')
      return globalThis.nativeSHA256(text)
    },
  }) }
}
