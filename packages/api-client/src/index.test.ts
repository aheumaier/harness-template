import { expect, test } from 'vitest';

import { problemOf } from './index';

test('problemOf returns the problem a generated fetcher threw', () => {
  const info = { type: 'about:blank', title: 'Not Found', status: 404 };
  expect(problemOf({ info })).toEqual(info);
});

test('problemOf returns undefined for an error that carries no well-formed problem', () => {
  expect(problemOf(new Error('network'))).toBeUndefined();
  expect(problemOf(null)).toBeUndefined();
  expect(problemOf('down')).toBeUndefined();
  expect(problemOf({ info: { title: 42 } })).toBeUndefined();
});
