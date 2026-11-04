import {useRef, useState} from 'react';
import {APIError} from '../api/client';

// failure turns a failed request into the message a form shows.
export function failure(error: unknown) {
  return error instanceof APIError ? error.message : 'The request did not finish. Check the page before trying again.';
}

// useLock allows one write at a time from a form; pending drives its buttons.
export function useLock() {
  const held = useRef(false);
  const [pending, setPending] = useState(false);
  return {
    pending,
    begin() {
      if (held.current) return false;
      held.current = true;
      setPending(true);
      return true;
    },
    end() {
      held.current = false;
      setPending(false);
    },
  };
}
