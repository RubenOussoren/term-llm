import type { APIClient } from './client';
import type { SwarmBoardDetail } from './generated/types';

/** Only the lazy Activity sheet needs worker messages. */
export function sessionActivityBoard(
  api: Pick<APIClient, 'get'>,
  sessionId: string,
  boardId: string,
  signal: AbortSignal,
) {
  return api.get<SwarmBoardDetail>(
    `/v1/sessions/${encodeURIComponent(sessionId)}/activity/swarm-boards/${encodeURIComponent(boardId)}`,
    signal,
  );
}
