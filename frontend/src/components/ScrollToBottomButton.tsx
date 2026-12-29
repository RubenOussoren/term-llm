import { useStore } from '../app/context';
import { Icon } from './Icon';

export function ScrollToBottomButton() {
  const store = useStore();
  return (
    <button
      type="button"
      class="btn scroll-to-bottom"
      aria-label="Scroll to bottom"
      title="Scroll to bottom"
      onMouseDown={(event) => event.preventDefault()}
      onClick={(event) => {
        store.selectionStore.clearTranscriptJump(true);
        if (event.detail === 0) document.getElementById('promptInput')?.focus();
      }}
    >
      <Icon class="glyph-icon" name="arrow-down" />
    </button>
  );
}
