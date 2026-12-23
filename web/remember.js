// Separate installations on the same origin by their PWA base path.
const loginStore = (() => {
  const slot = new URL(".", document.baseURI).pathname;
  function access(operation) {
    return new Promise((resolve, reject) => {
      const open = indexedDB.open("dkst-room-logins", 1);
      open.onupgradeneeded = () => open.result.createObjectStore("keys");
      open.onerror = () => reject(open.error);
      open.onsuccess = () => {
        const db = open.result;
        try {
          const tx = db.transaction("keys", "readwrite");
          const request = operation(tx.objectStore("keys"));
          tx.oncomplete = () => resolve(request.result);
          tx.onabort = () => reject(tx.error);
        } catch (err) {
          reject(err);
        } finally {
          db.close();
        }
      };
    });
  }

  async function save(value) {
    const wrappingKey = await crypto.subtle.generateKey(
      { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"],
    );
    const iv = crypto.getRandomValues(new Uint8Array(12));
    const ciphertext = await crypto.subtle.encrypt(
      { name: "AES-GCM", iv }, wrappingKey, new TextEncoder().encode(value),
    );
    await access(store => store.put({ wrappingKey, iv, ciphertext }, slot));
  }

  async function read() {
    const entry = await access(store => store.get(slot));
    if (!entry) return null;
    const plain = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv: entry.iv }, entry.wrappingKey, entry.ciphertext,
    );
    return new TextDecoder().decode(plain);
  }

  return { save, read, clear: () => access(store => store.delete(slot)) };
})();
