import { useEffect, useState } from 'preact/hooks';
import { useStore } from '../app/context';
import type { Session } from '../domain/types';

// Keep the excerpt local to the open preview, out of the persisted sidebar and
// the session selection path (which would also acknowledge unread messages).
export function useSessionExcerpt(session: Session): string {
  const store = useStore();
  const id = store.authRequired.value ? '' : session.id;
  const [reply, setReply] = useState<{ id: string; text: string }>();
  useEffect(() => {
    setReply(undefined);
    if (!id) return;
    const controller = new AbortController();
    const { signal } = controller;
    void store.endpoints.transcriptPreview(id, signal).then(
      (data) => {
        if (!signal.aborted && typeof data?.excerpt === 'string')
          setReply({ id, text: data.excerpt });
      },
      () => {
        // A cancelled request, offline session or older server leaves the metadata intact.
      },
    );
    return () => controller.abort();
  }, [store, id]);
  return reply?.id === id ? reply.text : '';
}
