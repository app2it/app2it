// Public or Protected (app2it sign-in, D86). The text carries the meaning;
// the colour only repeats it.
export function ProtectionBadge({protected: on}: {protected?: boolean}) {
  return on
    ? <span className="badge blue" title="Visitors must sign in with app2it"><span aria-hidden="true">🔒</span><span>Protected</span></span>
    : <span className="badge" title="Anyone with the link can use the app"><span>Public</span></span>;
}
