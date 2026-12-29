/**
 * Build-time replacement for `@wterm/core` (see `vite.config.ts`).
 *
 * The shell always passes a Ghostty core to `WTerm`, so wterm's own core, its
 * base64 WASM and its worker would only add dead weight to the binary. `WTerm`
 * needs just this name, and only when no core was given.
 */
export class WasmBridge {
  static load(): Promise<never> {
    return Promise.reject(new Error('The built-in terminal core is not bundled.'));
  }
}
