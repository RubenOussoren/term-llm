import type { Message } from '../domain/types';
import { SwarmInstructions } from './SwarmInstructions';
import { VoiceInputReceipt } from './VoiceInputReceipt';

export function UserMessageReceipts({ message }: { message: Message }) {
  return (
    <>
      {message.voiceInput && <VoiceInputReceipt input={message.voiceInput} />}
      {message.swarmInstructions && <SwarmInstructions />}
    </>
  );
}
