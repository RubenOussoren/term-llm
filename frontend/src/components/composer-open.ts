import type { AppStore } from '../stores/app-store';

/** An idle delegated session is read-only: it has no conversation composer to hold a draft. */
export function composerOpen(store: AppStore): boolean {
  const session = store.activeSession.value;
  return !(session?.delegated || session?.parentSessionId) || store.runActive.value;
}
