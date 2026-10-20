// Only direct input on a visible page can extend the server's idle deadline.
// Keep this gate across session refreshes so successful activity cannot reset it.
export class ActivityGate {
  private last = -Infinity;

  accept(event: Pick<Event, 'isTrusted' | 'type'>, visible: boolean, now: number): boolean {
    if (!event.isTrusted || !visible || !['pointerdown', 'keydown', 'scroll'].includes(event.type)) return false;
    if (now - this.last < 60_000) return false;
    this.last = now;
    return true;
  }
}
