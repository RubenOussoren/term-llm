import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { openShellTerminal, type ShellTerminal } from './shell-terminal';

const wasm = resolve(import.meta.dirname, '../../node_modules/@wterm/ghostty/wasm/ghostty-vt.wasm');
const bytes = (text: string) => new TextEncoder().encode(text);

describe('openShellTerminal', () => {
  const onData = vi.fn();
  let host: HTMLElement;
  let terminal: ShellTerminal;

  beforeEach(async () => {
    const binary = await readFile(wasm);
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(binary)),
    );
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
      },
    );
    onData.mockClear();
    host = document.createElement('div');
    document.body.append(host);
    terminal = await openShellTerminal(
      host,
      { onData, onResize: vi.fn() },
      new AbortController().signal,
    );
  });

  afterEach(() => {
    terminal.dispose();
    host.remove();
    vi.unstubAllGlobals();
  });

  const shown = async () => {
    await new Promise((done) => requestAnimationFrame(done));
    return host.querySelector('.term-grid')?.textContent ?? '';
  };

  it('answers live terminal queries but not replayed ones', () => {
    terminal.write(bytes('\x1b[6n'), true);
    expect(onData).not.toHaveBeenCalled();
    terminal.write(bytes('\x1b[6n'));
    expect(onData).toHaveBeenCalledWith('\x1b[1;1R');
  });

  it('confirms Kitty graphics support', () => {
    terminal.write(bytes('\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\'));
    expect(onData).toHaveBeenCalledWith('\x1b_Gi=31;OK\x1b\\');
  });

  it('hides shell collaboration markers', async () => {
    terminal.write(bytes('before\x1b]7770;P;nonce\x07after'));
    expect(await shown()).toContain('beforeafter');
  });

  it('clears text and unfinished sequences on reset', async () => {
    terminal.write(bytes('stale\x1b_Gi=1,m=1;AAAA'));
    terminal.reset();
    terminal.write(bytes('fresh'));
    const text = await shown();
    expect(text).toContain('fresh');
    expect(text).not.toContain('stale');
  });

  it('leaves nothing behind when disposed', () => {
    terminal.dispose();
    expect(host.childElementCount).toBe(0);
  });
});
