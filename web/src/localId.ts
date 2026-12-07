// localId returns the id of a comment held in the browser.
//
// crypto.randomUUID exists only in secure contexts: https, localhost and
// 127.0.0.1. A review opened through the machine's own address over http is
// not one, so the id is built from crypto.getRandomValues, which every
// context has, in the shape of a version 4 UUID. Should even that be
// missing, Math.random stands in: the id never leaves the browser.
export function localId(): string {
    const bytes = new Uint8Array(16);
    if (globalThis.crypto?.getRandomValues) {
        globalThis.crypto.getRandomValues(bytes);
    } else {
        for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
    }
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
