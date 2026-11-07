import {useEffect, useId, useRef, useState} from 'react';
import {APIError, request} from '../api/client';
import type {SCIMGroupSummary, TeamInfo} from '../api/types';
import {Loading, useResource} from '../shared/Resource';
import {reloadPage} from '../shared/navigation';

export function TeamGroupLink({orgSlug, team}: {orgSlug: string; team: TeamInfo}) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return <>
    <button type="button" ref={trigger} onClick={() => setOpen(true)}>{team.scim_group_id ? 'Unlink group' : 'Link identity provider group'}</button>
    {open ? <GroupDialog orgSlug={orgSlug} team={team} onClose={() => { setOpen(false); trigger.current?.focus(); }}/> : null}
  </>;
}

function GroupDialog({orgSlug, team, onClose}: {orgSlug: string; team: TeamInfo; onClose: () => void}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleID = useId();
  const descriptionID = useId();
  const [group, setGroup] = useState('');
  const [pending, setPending] = useState(false);
  const held = useRef(false);
  const [message, setMessage] = useState('');
  const unlink = !!team.scim_group_id;
  useEffect(() => { dialog.current?.showModal(); }, []);
  function close() {
    dialog.current?.close();
    onClose();
  }
  async function save() {
    if (held.current || (!unlink && !group)) return;
    held.current = true; setPending(true); setMessage('');
    try {
      await request('/api/orgs/' + encodeURIComponent(orgSlug) + '/teams/' + encodeURIComponent(team.slug) + '/scim-group', {
        method: unlink ? 'DELETE' : 'PUT', body: unlink ? undefined : {group},
      });
      reloadPage();
    } catch (error) {
      setMessage(error instanceof APIError ? error.message : 'The request did not finish. Check the team before trying again.');
    } finally { held.current = false; setPending(false); }
  }
  return <dialog className="confirm team-group-dialog" ref={dialog} aria-labelledby={titleID} aria-describedby={descriptionID}
    onCancel={event => { event.preventDefault(); if (!held.current) close(); }}>
    <h2 id={titleID}>{unlink ? 'Unlink group from ' : 'Link a group to '}{team.name}</h2>
    <p id={descriptionID}>{unlink
      ? 'Stop syncing membership from ' + (team.scim_group_name || team.scim_group_id) + '. The team returns to its manually maintained members from before linking. Current group members may lose project access; earlier manual members may regain it. Project grants stay in place.'
      : 'The selected group will control this team’s membership and access to its projects. Existing manual membership is replaced while linked. Manage members in your identity provider.'}</p>
    {!unlink ? <GroupPicker orgSlug={orgSlug} value={group} onChange={id => { setGroup(id); setMessage(''); }} disabled={pending}/> : null}
    {message ? <p role="alert">{message}</p> : null}
    <div className="form-actions">
      <button type="button" className="button primary" disabled={pending || (!unlink && !group)} onClick={() => { void save(); }}>{pending ? 'Saving…' : unlink ? 'Unlink group' : 'Link group'}</button>
      <button type="button" disabled={pending} onClick={close}>Cancel</button>
    </div>
  </dialog>;
}

function GroupPicker({orgSlug, value, onChange, disabled}: {orgSlug: string; value: string; onChange: (id: string) => void; disabled: boolean}) {
  const result = useResource<SCIMGroupSummary[]>('/api/orgs/' + encodeURIComponent(orgSlug) + '/scim-groups');
  const id = useId();
  if (result.error) return <p role="alert">Unable to load identity provider groups: {result.error.message}. Close this dialog and try again.</p>;
  if (!result.data) return <Loading/>;
  if (result.data.length === 0) return <p>No groups have been pushed yet. In your identity provider, push a group to app2it, then close and reopen this dialog.</p>;
  return <div className="form">
    <label htmlFor={id}>Identity provider group</label>
    <select id={id} value={value} disabled={disabled} onChange={event => onChange(event.target.value)}>
      <option value="">Choose a pushed group</option>
      {result.data.map(group => <option key={group.id} value={group.id}>{group.display_name} ({group.id})</option>)}
    </select>
  </div>;
}
