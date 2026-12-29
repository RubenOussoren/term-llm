import { fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, expect, it, vi } from 'vitest';
import { StoreContext } from '../app/context';
import { AppStore, type LightboxState } from '../stores/app-store';
import { testConfig } from '../stores/store-test-fixtures';
import { Lightbox } from './Lightbox';

const photo = { key: 'a', src: 'blob:a', type: 'image' as const, name: 'ridge.png' };
let store: AppStore;

function preview(media: LightboxState) {
  store = new AppStore(testConfig);
  store.lightbox.value = media;
  const { container } = render(
    <StoreContext.Provider value={store}>
      <Lightbox />
    </StoreContext.Provider>,
  );
  return () => container.querySelector('.lightbox-name');
}

afterEach(() => store.dispose());

it('updates draft metadata when navigating and removing gallery images', () => {
  const items = [
    { ...photo, width: 1200, height: 800, size: 2048 },
    { ...photo, key: 'b', src: 'blob:b', name: 'coast.png', width: 640, height: 480, size: 800 },
  ];
  const onRemove = vi.fn();
  const meta = preview({ ...items[0], items, onRemove });
  expect(meta()).toHaveAttribute('title', 'ridge.png · 1200×800 · 2 KB');
  fireEvent.click(screen.getByRole('button', { name: 'Next media' }));
  expect(meta()).toHaveTextContent(/coast.png.*640×480 · 800 B/);
  fireEvent.click(screen.getByRole('button', { name: 'Remove coast.png' }));
  expect(onRemove).toHaveBeenCalledWith(items[1]);
  expect(meta()).toHaveTextContent(/ridge.png.*1200×800 · 2 KB/);
});

it('uses decoded dimensions for restored images without leaking them to the next image', () => {
  const items = [
    { ...photo, size: 16384 },
    { ...photo, key: 'b', src: 'blob:b', name: 'coast.png' },
  ];
  const meta = preview({ ...items[0], items, onRemove: vi.fn() });
  expect(meta()).toHaveAttribute('title', 'ridge.png · 16 KB');
  const img = screen.getByRole('img', { name: photo.name });
  Object.defineProperties(img, { naturalWidth: { value: 1440 }, naturalHeight: { value: 900 } });
  fireEvent.load(img);
  expect(meta()).toHaveTextContent('1440×900 · 16 KB');
  fireEvent.click(screen.getByRole('button', { name: 'Next media' }));
  expect(meta()).toHaveTextContent(/^coast\.png$/);
});

it('keeps the ordinary filename for non-draft previews', () => {
  const meta = preview({ ...photo, width: 800, height: 600, size: 1024 });
  expect(meta()).toHaveTextContent(/^ridge\.png$/);
});
