// A minimal uncompressed ZIP writer, enough for three small text files.
const table = Uint32Array.from({ length: 256 }, (_, n) => {
  for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1
  return n >>> 0
})
const crc = (b: Uint8Array) => (b.reduce((c, x) => table[(c ^ x) & 255]! ^ (c >>> 8), 0xffffffff) ^ 0xffffffff) >>> 0

export function zip(files: Record<string, string>): Blob {
  const enc = new TextEncoder()
  const parts: Uint8Array<ArrayBuffer>[] = []
  const directory: Uint8Array<ArrayBuffer>[] = []
  let offset = 0
  const entry = (sig: number, name: Uint8Array, body: Uint8Array, central: boolean) => {
    const size = central ? 46 : 30
    const b = new Uint8Array(size + name.length)
    const v = new DataView(b.buffer)
    v.setUint32(0, sig, true)
    const at = central ? 6 : 4 // the central record has one extra version field
    if (central) v.setUint16(4, 20, true)
    v.setUint16(at, 20, true)
    v.setUint16(at + 2, 0x800, true) // UTF-8 names
    v.setUint16(at + 8, 0x21, true) // 1980-01-01, so equal input gives an equal file
    v.setUint32(at + 10, crc(body), true)
    v.setUint32(at + 14, body.length, true)
    v.setUint32(at + 18, body.length, true)
    v.setUint16(at + 22, name.length, true)
    if (central) v.setUint32(42, offset, true)
    b.set(name, size)
    return b
  }
  for (const [path, text] of Object.entries(files)) {
    const name = enc.encode(path)
    const body = enc.encode(text)
    directory.push(entry(0x02014b50, name, body, true))
    const head = entry(0x04034b50, name, body, false)
    parts.push(head, body)
    offset += head.length + body.length
  }
  const size = directory.reduce((n, d) => n + d.length, 0)
  const end = new Uint8Array(22)
  const v = new DataView(end.buffer)
  v.setUint32(0, 0x06054b50, true)
  v.setUint16(8, directory.length, true)
  v.setUint16(10, directory.length, true)
  v.setUint32(12, size, true)
  v.setUint32(16, offset, true)
  return new Blob([...parts, ...directory, end], { type: 'application/zip' })
}
