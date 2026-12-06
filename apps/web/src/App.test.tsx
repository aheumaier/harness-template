import { useGetHealth } from '@harness-template/api-client';
import { beforeEach, expect, test, vi } from 'vitest';

import { App } from './App';
import { renderWithProviders } from './renderWithProviders';

// The real hook stays pending in a server render, so the other states are set on a mock of it.
vi.mock('@harness-template/api-client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@harness-template/api-client')>()),
  useGetHealth: vi.fn(),
}));

type Health = ReturnType<typeof useGetHealth>;

function renderWith(state: Partial<Health>): string {
  vi.mocked(useGetHealth).mockReturnValue(state as Health);
  return renderWithProviders(<App />);
}

beforeEach(() => {
  vi.mocked(useGetHealth).mockReset();
});

test('renders the shell before the health check resolves', () => {
  const html = renderWith({ isPending: true, isError: false });
  expect(html).toContain('harness-template');
  expect(html).toContain('checking…');
});

test('shows the API status once the health check answers', () => {
  const html = renderWith({ isPending: false, isError: false, data: { status: 'ok' } });
  expect(html).toContain('API: <!-- -->ok');
});

test('shows the problem title when the health check fails with a problem', () => {
  const error = { info: { type: 'about:blank', title: 'Service Unavailable', status: 503 } };
  const html = renderWith({ isPending: false, isError: true, error });
  expect(html).toContain('API: <!-- -->Service Unavailable');
});

test('shows unreachable when the health check fails without a problem', () => {
  const html = renderWith({ isPending: false, isError: true, error: new Error('network') });
  expect(html).toContain('API: <!-- -->unreachable');
});
