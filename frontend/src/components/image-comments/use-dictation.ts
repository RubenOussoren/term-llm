import { useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import { DeferredVoiceOperation } from '../../platform/deferred-voice';
import type { AppStore } from '../../stores/app-store';

export function useDictation(store: AppStore, onText: (text: string) => void) {
  const deliver = useRef(onText);
  deliver.current = onText;
  const voice = useMemo(
    () =>
      new DeferredVoiceOperation(
        (form, controls) => store.endpoints.transcribe(form, controls),
        () => true,
      ),
    [store],
  );
  const [{ phase, error, capability }, setSnapshot] = useState(voice.snapshot);
  useLayoutEffect(() => {
    const unsubscribe = voice.subscribe((snapshot) => {
      setSnapshot(snapshot);
      if (snapshot.phase === 'complete' && snapshot.transcript)
        deliver.current(snapshot.transcript);
      if (snapshot.phase === 'complete' || snapshot.phase === 'cancelled')
        queueMicrotask(() => voice.settle());
    });
    return () => {
      unsubscribe();
      voice.dispose();
    };
  }, [voice]);
  const recording = phase === 'recording';
  return {
    available: capability.supported && !store.linkedDevicesMode.value,
    recording,
    busy: ['requesting-permission', 'preparing', 'transcribing'].includes(phase),
    error: phase === 'failed' ? error || 'Dictation failed.' : '',
    toggle: () => (recording ? voice.stop() : void voice.start('image-comment', 0)),
    voice,
  };
}
