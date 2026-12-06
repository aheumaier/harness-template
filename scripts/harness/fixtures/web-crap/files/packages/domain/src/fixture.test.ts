import { expect, test } from 'vitest';

import { fixtureCrap } from './fixture';

test.each([0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10])('fixtureCrap(%i)', (a) => {
  expect(fixtureCrap(a)).toBe(10 * a);
});
