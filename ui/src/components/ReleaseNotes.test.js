import React from 'react';
import {render, screen, cleanup, waitFor} from '@testing-library/react';
import {afterEach, describe, expect, it, vi} from 'vitest';

vi.mock('react-i18next', () => ({useTranslation: () => ({t: key => key})}));
vi.mock('axios', () => ({default: {post: vi.fn(() => Promise.resolve({data: {data: {version: '5.22.17'}}}))}}));

import ReleaseNotes from './ReleaseNotes';

afterEach(cleanup);

describe('ReleaseNotes', () => {
  it('renders the latest release, marks the running version, and keeps full changes collapsed', async () => {
    const {container} = render(<ReleaseNotes />);
    expect(screen.getByText('v5.22.17')).toBeTruthy();
    expect(screen.getByText('console.releasePageHint')).toBeTruthy();
    expect(await screen.findByText('console.releaseCurrent')).toBeTruthy();
    const details = container.querySelectorAll('details');
    expect(details.length).toBeGreaterThan(0);
    for (const d of details) {
      expect(d.open).toBe(false);
    }
    expect(container.querySelector('a[href="https://twhomegh.github.io/oryx/changelog/"]')).toBeTruthy();
    expect(container.textContent).toContain('ossrs/srs:7');
    expect(container.textContent).toContain('valkey/valkey:8.1.10');
    await waitFor(() => expect(screen.getByText('console.releaseCurrent')).toBeTruthy());
  });
});
