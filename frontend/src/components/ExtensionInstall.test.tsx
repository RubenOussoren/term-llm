import { fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { APIError } from '../api/client';
import { StoreContext } from '../app/context';
import { AppStore } from '../stores/app-store';
import { testConfig } from '../stores/store-test-fixtures';
import type { ExtensionPlan, ExtensionStatus } from '../stores/extension-runtime';
import { ExtensionSettings } from './ExtensionSettings';

const install = vi.hoisted(() => ({
  catalog: vi.fn(),
  previewInstall: vi.fn(),
  previewUpdate: vi.fn(),
  review: vi.fn(),
  apply: vi.fn(),
  discard: vi.fn(),
  rollback: vi.fn(),
  remove: vi.fn(),
}));
vi.mock('../api/extension-install', () => ({ extensionInstallEndpoints: () => install }));

const baseStatus: ExtensionStatus = {
  directory: '/tmp/extensions',
  enabled: [],
  entries: [],
  errors: [],
  generation: 'g1',
  source: 'extension-file',
  disabled: false,
  config_revision: 'r1',
  config_path: '/tmp/extensions/extensions.yaml',
  installed: {},
};

const jsPlan: ExtensionPlan = {
  plan_id: 'p1',
  id: 'glow',
  title: 'Glow',
  description: 'A soft glow',
  source: 'someone/term-llm-glow',
  commit: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
  official: false,
  has_js: true,
  adds_js: false,
  up_to_date: false,
  file_count: 3,
  size: 2048,
  findings: [],
  review_recommended: true,
  reviewed: false,
  review_unavailable: false,
  risky: false,
};

const installedStatus: ExtensionStatus = {
  ...baseStatus,
  entries: [{ id: 'glow', title: 'Glow', description: '' }],
  installed: {
    glow: { source: 'someone/term-llm-glow', commit: jsPlan.commit, has_js: true },
  },
};

function view(status: ExtensionStatus = baseStatus) {
  const store = new AppStore(testConfig);
  vi.spyOn(store.endpoints, 'extensionsStatus').mockResolvedValue(status);
  render(
    <StoreContext.Provider value={store}>
      <ExtensionSettings />
    </StoreContext.Provider>,
  );
  return store;
}

async function previewGlow(store: AppStore, plan: ExtensionPlan) {
  install.previewInstall.mockResolvedValue(plan);
  const input = await screen.findByLabelText('Install from GitHub');
  fireEvent.input(input, { target: { value: 'someone/term-llm-glow' } });
  fireEvent.click(screen.getByRole('button', { name: 'Preview' }));
  await screen.findByText('A soft glow');
}

afterEach(() => {
  vi.restoreAllMocks();
  for (const fn of Object.values(install)) fn.mockReset();
});

describe('ExtensionSettings install from GitHub', () => {
  it('scans JavaScript extensions by default before installing', async () => {
    const store = view();
    await previewGlow(store, jsPlan);
    expect(screen.getByLabelText(/Scan for safety/)).toBeChecked();
    const review = install.review.mockResolvedValue({
      ...jsPlan,
      reviewed: true,
      review: { model: 'fake', summary: 'Shows a glow.', concerns: [], incomplete: false },
    });
    const apply = install.apply.mockResolvedValue(installedStatus);
    fireEvent.click(screen.getByRole('button', { name: 'Scan and install' }));
    await screen.findByText(/Installed glow/);
    expect(review).toHaveBeenCalledWith('p1');
    expect(apply).toHaveBeenCalledWith('p1', { accept_risk: false, allow_js: false });
    expect(screen.getByText('someone/term-llm-glow')).toBeInTheDocument();
  });

  it('stops after a risky review until the risk is accepted', async () => {
    const store = view();
    await previewGlow(store, jsPlan);
    install.review.mockResolvedValue({
      ...jsPlan,
      reviewed: true,
      risky: true,
      review: {
        model: 'fake',
        summary: 'Sends your token away.',
        concerns: [{ severity: 'high', file: 'main.js', line: 3, what: 'Uploads the token' }],
        incomplete: false,
      },
    });
    const apply = install.apply.mockResolvedValue(installedStatus);
    fireEvent.click(screen.getByRole('button', { name: 'Scan and install' }));
    await screen.findByText('Uploads the token');
    expect(apply).not.toHaveBeenCalled();
    const installButton = screen.getByRole('button', { name: 'Install' });
    expect(installButton).toBeDisabled();
    fireEvent.click(screen.getByLabelText(/accept the risk/));
    fireEvent.click(installButton);
    await waitFor(() =>
      expect(apply).toHaveBeenCalledWith('p1', { accept_risk: true, allow_js: false }),
    );
  });

  it('skips the review when the scan is unchecked', async () => {
    const store = view();
    await previewGlow(store, jsPlan);
    const review = install.review;
    const apply = install.apply.mockResolvedValue(installedStatus);
    fireEvent.click(screen.getByLabelText(/Scan for safety/));
    fireEvent.click(screen.getByRole('button', { name: 'Install' }));
    await waitFor(() => expect(apply).toHaveBeenCalled());
    expect(review).not.toHaveBeenCalled();
  });

  it('needs JavaScript approval for an update that adds it', async () => {
    view({
      ...installedStatus,
      installed: { glow: { ...installedStatus.installed!.glow, has_js: false } },
    });
    install.previewUpdate.mockResolvedValue({
      ...jsPlan,
      plan_id: 'p2',
      current_commit: 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',
      adds_js: true,
      review_recommended: false,
      changes: { added: ['main.js'], changed: ['extension.yaml'], removed: [], dropped: [] },
      permissions: { connect: ['https://old.example.com', 'https://api.example.com'] },
      added_permissions: { connect: ['https://api.example.com'] },
    });
    fireEvent.click(await screen.findByRole('button', { name: 'Check Glow for an update' }));
    await screen.findByText('+ main.js');
    const network = screen.getByText('Network').nextElementSibling;
    expect(network).toHaveTextContent(
      'Connects to https://old.example.com, https://api.example.com (new)',
    );
    const update = screen.getByRole('button', { name: 'Update' });
    expect(update).toBeDisabled();
    fireEvent.click(screen.getByLabelText(/Allow this extension to run JavaScript/));
    expect(update).not.toBeDisabled();
  });
});

describe('ExtensionPlanReview findings', () => {
  it('lists high findings first and collapses the rest', async () => {
    const store = view();
    const finding = (severity: 'high' | 'medium' | 'low', line: number) => ({
      rule: `r${line}`,
      label: `${severity} thing ${line}`,
      severity,
      file: 'main.js',
      line,
      excerpt: 'x',
    });
    await previewGlow(store, {
      ...jsPlan,
      risky: true,
      findings: [
        ...Array.from({ length: 8 }, (_, i) => finding('medium', i + 1)),
        finding('high', 99),
      ],
    });
    expect(screen.getByText(/9 findings, 1 high/)).toBeInTheDocument();
    const items = screen.getAllByRole('listitem');
    expect(items[0]).toHaveTextContent('high thing 99');
    expect(screen.getByText('Show 3 more')).toBeInTheDocument();
  });
});

describe('ExtensionSettings install edge cases', () => {
  it('discards the preview on cancel', async () => {
    const store = view();
    await previewGlow(store, jsPlan);
    install.discard.mockResolvedValue({ ok: true });
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(install.discard).toHaveBeenCalledWith('p1');
    expect(await screen.findByLabelText('Install from GitHub')).toBeInTheDocument();
  });

  it('returns to the form when the preview expired', async () => {
    const store = view();
    await previewGlow(store, { ...jsPlan, review_recommended: false });
    install.apply.mockRejectedValue(new APIError('expired', 410, 'extension_plan_expired'));
    install.discard.mockResolvedValue({ ok: true });
    fireEvent.click(screen.getByRole('button', { name: 'Install' }));
    await screen.findByText(/That preview expired/);
    expect(screen.getByLabelText('Install from GitHub')).toBeInTheDocument();
  });

  it('shows a remove warning and keeps the list current', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    view(installedStatus);
    install.remove.mockResolvedValue({
      ...baseStatus,
      warning: 'Removed glow, but serve.extensions in your config still lists it; remove it there.',
    });
    fireEvent.click(await screen.findByRole('button', { name: 'Remove Glow' }));
    await screen.findByText(/still lists it/);
    expect(screen.queryByText('Glow')).not.toBeInTheDocument();
  });
});

describe('Extension catalog', () => {
  const glow = {
    id: 'glow',
    title: 'Glow',
    source: 'term-llm/term-llm-contrib/themes/glow',
    description: 'Warm colors',
  };
  const notes = {
    id: 'notes',
    title: 'Notes',
    source: 'example/notes',
    description: 'Save snippets',
    database: true,
  };
  const catalog = { version: 1, extensions: [glow, notes] };

  it('loads on open, filters locally, and previews the displayed source through normal review', async () => {
    install.catalog.mockResolvedValue(catalog);
    install.previewInstall.mockResolvedValue({ ...jsPlan, source: glow.source, official: true });
    view();
    const browse = await screen.findByText('Browse extensions');
    expect(install.catalog).not.toHaveBeenCalled();
    fireEvent.click(browse);
    await screen.findByText(glow.source);
    expect(screen.queryByText(/Official/)).toBeNull();
    const link = screen.getByRole('link', { name: glow.source });
    expect(link).toHaveAttribute(
      'href',
      'https://github.com/term-llm/term-llm-contrib/tree/HEAD/themes/glow',
    );
    expect(link).toHaveAttribute('rel', 'noopener noreferrer');
    expect(screen.getByRole('link', { name: notes.source })).toHaveAttribute(
      'href',
      'https://github.com/example/notes',
    );
    expect(screen.getByText(/Bundled/)).toBeInTheDocument();
    expect(screen.getByText(/External/)).toBeInTheDocument();
    expect(screen.getByText('term-llm extensions install example/notes')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Preview Notes' })).toBeNull();
    const search = screen.getByRole('searchbox');
    fireEvent.input(search, { target: { value: 'missing' } });
    expect(screen.getByText('No extensions found.')).toBeInTheDocument();
    fireEvent.input(search, { target: { value: 'WARM' } });
    expect(screen.queryByText(notes.source)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Preview Glow' }));
    await screen.findByText(jsPlan.description!);
    expect(install.previewInstall).toHaveBeenCalledWith(glow.source, '');
    expect(install.apply).not.toHaveBeenCalled();
    expect(screen.getByText(/Official/)).toBeInTheDocument();
    install.discard.mockResolvedValue({ ok: true });
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.getByRole('searchbox')).toHaveValue('WARM');
    expect(install.catalog).toHaveBeenCalledTimes(1);
  });

  it('distinguishes installed paths under custom IDs from occupied IDs', async () => {
    install.catalog.mockResolvedValue({
      version: 1,
      extensions: [
        glow,
        { ...glow, id: 'rain', title: 'Rain', source: 'term-llm/term-llm-contrib/themes/rain' },
        notes,
      ],
    });
    view({
      ...baseStatus,
      enabled: ['notes'],
      entries: [{ id: 'rain', title: 'Local', description: '' }],
      installed: { sun: { source: glow.source + '@v2', commit: 'abc', has_js: false } },
    });
    fireEvent.click(await screen.findByText('Browse extensions'));
    await screen.findByText('Installed as');
    expect(screen.getByText('sun')).toBeInTheDocument();
    expect(screen.getAllByText('ID in use:')).toHaveLength(2);
    expect(screen.queryByRole('button', { name: /Preview / })).toBeNull();
    expect(screen.queryByText(/term-llm extensions install/)).toBeNull();
  });

  it('shows the existing source when a listing moves to a standalone repository', async () => {
    const original = 'term-llm/term-llm-contrib/extensions/glow';
    install.catalog.mockResolvedValue({
      version: 1,
      extensions: [{ ...glow, source: 'example/glow' }],
    });
    view({
      ...baseStatus,
      installed: { glow: { source: original, commit: 'abc', has_js: false } },
    });
    fireEvent.click(await screen.findByText('Browse extensions'));
    await screen.findByText(original);
    expect(screen.getByText(/To switch sources/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Preview Glow' })).toBeNull();
  });

  it('rejects non-canonical sources before displaying links or commands', async () => {
    install.catalog.mockResolvedValue({
      version: 1,
      extensions: [{ ...notes, source: 'https://example.com/repo' }],
    });
    view();
    fireEvent.click(await screen.findByText('Browse extensions'));
    await screen.findByText('Unsupported extension catalog.');
    expect(screen.queryByRole('link', { name: /example.com/ })).toBeNull();
    expect(screen.queryByText(/term-llm extensions install/)).toBeNull();
  });

  it('retries a failed load and accepts a manual catalog ID', async () => {
    install.catalog.mockRejectedValueOnce(new Error('Catalog offline')).mockResolvedValue(catalog);
    install.previewInstall.mockResolvedValue({ ...jsPlan, source: glow.source });
    view();
    fireEvent.click(await screen.findByText('Browse extensions'));
    await screen.findByText('Catalog offline');
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await screen.findByText(glow.source);
    fireEvent.input(screen.getByLabelText('Install from GitHub'), { target: { value: ' glow ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }));
    await screen.findByText(jsPlan.description!);
    expect(install.previewInstall).toHaveBeenCalledWith('glow', '');
  });
});
