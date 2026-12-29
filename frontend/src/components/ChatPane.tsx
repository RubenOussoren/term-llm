import type { ComponentChildren } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import { useStore } from '../app/context';
import { composerOpen } from './composer-open';

export function ChatPane({ children }: { children: ComponentChildren }) {
  const store = useStore();
  const [dragging, setDragging] = useState(false);
  const canAttach = store.composer.attachmentsAllowed.value && composerOpen(store);
  // Chromium offers an image dragged from this page as a file too.
  const pageDrag = useRef<Node | null>(null);
  useEffect(() => {
    const start = (event: DragEvent) => {
      pageDrag.current = event.target as Node;
    };
    const end = () => {
      pageDrag.current = null;
    };
    document.addEventListener('dragstart', start);
    document.addEventListener('dragend', end);
    return () => {
      document.removeEventListener('dragstart', start);
      document.removeEventListener('dragend', end);
    };
  }, []);
  const fileTransfer = (event: DragEvent) => {
    // A source removed mid-drag never reports dragend, so it must not block later drops.
    if (pageDrag.current?.isConnected) return null;
    return event.dataTransfer?.types.includes('Files') ? event.dataTransfer : null;
  };
  const trackFiles = (event: DragEvent) => {
    const transfer = fileTransfer(event);
    if (!transfer) return;
    event.preventDefault();
    transfer.dropEffect = canAttach ? 'copy' : 'none';
    setDragging(true);
  };
  return (
    <main
      class="main"
      id="appMain"
      onDragEnter={trackFiles}
      onDragOver={trackFiles}
      onDrop={(event) => {
        setDragging(false);
        const transfer = fileTransfer(event);
        if (!transfer) return;
        event.preventDefault();
        if (canAttach) store.addAttachments(transfer.files);
      }}
    >
      {children}
      {dragging && canAttach && (
        <div
          class="drop-overlay"
          role="status"
          onDragLeave={() => setDragging(false)}
          onPointerMove={() => setDragging(false)}
        >
          <span class="drop-overlay-label">Drop files here</span>
        </div>
      )}
    </main>
  );
}
