import { WTerm } from '@wterm/dom';
import { GhosttyCore } from '@wterm/ghostty';
import wasmPath from '@wterm/ghostty/ghostty-vt.wasm?url';
import '@wterm/dom/src/terminal.css';

const SCROLLBACK_LINES = 10_000;
/** RIS: also ends an escape sequence cut off by a dropped stream. */
const FULL_RESET = '\x1bc';

export interface PixelSize {
  width: number;
  height: number;
}

export interface ShellTerminal {
  readonly cols: number;
  readonly rows: number;
  /** Size of the character grid in CSS pixels, or null before it has a layout. */
  pixelSize(): PixelSize | null;
  /**
   * Shows PTY output. `replay` marks output that an earlier terminal already
   * showed: queries in it were answered then, and a second answer would reach
   * the shell prompt as typed text.
   */
  write(data: Uint8Array, replay?: boolean): void;
  reset(): void;
  focus(): void;
  dispose(): void;
}

export interface ShellTerminalEvents {
  onData(data: string): void;
  onResize(cols: number, rows: number): void;
}

/**
 * Opens a terminal filling `host`. Colors and fonts come from
 * `shell-terminal.css`. Rejects if `signal` aborts while the core downloads.
 */
export async function openShellTerminal(
  host: HTMLElement,
  events: ShellTerminalEvents,
  signal: AbortSignal,
): Promise<ShellTerminal> {
  const core = await GhosttyCore.load({ wasmPath, scrollbackLines: SCROLLBACK_LINES });
  signal.throwIfAborted();
  const element = document.createElement('div');
  element.className = 'shell-terminal-screen';
  host.append(element);
  let replaying = false;
  const term = new WTerm(element, {
    core,
    cursorBlink: true,
    onData: (data) => {
      if (!replaying) events.onData(data);
    },
    onResize: (cols, rows) => events.onResize(cols, rows),
  });
  const dispose = () => {
    term.destroy();
    core.dispose();
    element.remove();
  };
  try {
    await term.init();
  } catch (error) {
    dispose();
    throw error;
  }
  const cssPixels = (name: string) => parseFloat(element.style.getPropertyValue(name)) || 0;
  return {
    get cols() {
      return term.cols;
    },
    get rows() {
      return term.rows;
    },
    pixelSize() {
      const width = Math.round(term.cols * cssPixels('--term-cell-width'));
      const height = Math.round(term.rows * cssPixels('--term-row-height'));
      return width > 0 && height > 0 ? { width, height } : null;
    },
    write(data, replay = false) {
      replaying = replay;
      try {
        // Replies are delivered before write() returns, so typing is never dropped.
        term.write(data);
      } finally {
        replaying = false;
      }
    },
    reset: () => term.write(FULL_RESET),
    focus: () => term.focus(),
    dispose,
  };
}
