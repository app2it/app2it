import {afterEach, expect, it, vi} from 'vitest';
import {ActivityGate} from './activity';
afterEach(() => vi.useRealTimers());
it('coalesces real input to one request per minute and ignores invisible activity', () => {
  vi.useFakeTimers();
  const gate = new ActivityGate();
  const input = {isTrusted: true, type: 'keydown'};
  expect(gate.accept(input, false, Date.now())).toBe(false);
  expect(gate.accept({...input, isTrusted: false}, true, Date.now())).toBe(false);
  expect(gate.accept({...input, type: 'message'}, true, Date.now())).toBe(false);
  expect(gate.accept(input, true, Date.now())).toBe(true);
  vi.advanceTimersByTime(59_999);
  expect(gate.accept({...input, type: 'scroll'}, true, Date.now())).toBe(false);
  vi.advanceTimersByTime(1);
  expect(gate.accept(input, true, Date.now())).toBe(true);
});
