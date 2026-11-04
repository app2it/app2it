import {afterEach,beforeEach,expect,it,vi} from 'vitest';
import {act,cleanup,fireEvent,render,screen,waitFor,within} from '@testing-library/react';
import {setCSRF} from '../api/client';
import {AdminStatus} from './Status';

const invalidate=vi.fn();
vi.mock('../auth/session',()=>({useSession:()=>({invalidate})}));

const now=new Date('2026-11-03T12:00:30Z');
const base={checked_at:now.toISOString(),databases:true,github:false,preview_links:true,jobs:true,runtime_history:false};
const healthy=(id:string,name:string,detail?:Record<string,string>)=>({component:id,name,state:'healthy',detail,checked_at:'2026-11-03T12:00:00Z'});

beforeEach(()=>{invalidate.mockClear();vi.useFakeTimers({shouldAdvanceTime:true});vi.setSystemTime(now);});
afterEach(()=>{cleanup();setCSRF();vi.useRealTimers();vi.unstubAllGlobals();vi.restoreAllMocks();});

function serve(...bodies:unknown[]){
 const calls:{url:string;method:string}[]=[];
 let i=0;
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  calls.push({url:String(path),method:init?.method??'GET'});
  const body=bodies[Math.min(i++,bodies.length-1)];
  return new Response(JSON.stringify(body),{headers:{'Content-Type':'application/json'}});
 }));
 return calls;
}

it('shows each component with its state, detail and age',async()=>{
 serve({...base,ready:true,components:[healthy('api','Control-plane API',{uptime:'2h'}),healthy('database','Metadata database',{latency:'3ms',connections:'2 / 10'})]});
 render(<AdminStatus/>);
 const table=await screen.findByRole('table',{name:'Component observations'});
 const db=within(table).getByRole('row',{name:/Metadata database/});
 expect(db.textContent).toContain('Healthy');
 expect(db.textContent).toContain('latency 3ms');
 expect(db.textContent).toContain('connections 2 / 10');
 expect(db.textContent).toContain('30 seconds ago');
 expect(screen.getByText('All components healthy.')).toBeTruthy();
});

it('shows a note without its key',async()=>{
 serve({...base,ready:true,components:[healthy('apps','Apps',{note:'no apps deployed yet'})]});
 render(<AdminStatus/>);
 const table=await screen.findByRole('table',{name:'Component observations'});
 const row=within(table).getByRole('row',{name:/Apps/});
 expect(row.textContent).toContain('no apps deployed yet');
 expect(row.textContent).not.toContain('note no apps');
});

it('names degraded and unknown components and never claims all healthy',async()=>{
 serve({...base,ready:false,components:[
  healthy('api','Control-plane API'),
  {component:'git',name:'Git server',state:'degraded',reason:'git server answered 503',checked_at:'2026-11-03T12:00:00Z'},
  {component:'logs',name:'Runtime log history',state:'unknown',reason:'not checked yet',checked_at:'0001-01-01T00:00:00Z'},
 ]});
 render(<AdminStatus/>);
 const warning=await screen.findByText(/Needs attention:/);
 expect(warning.textContent).toContain('Git server (degraded)');
 expect(warning.textContent).toContain('Runtime log history (unknown)');
 expect(screen.queryByText('All components healthy.')).toBeNull();
 const git=screen.getByRole('row',{name:/Git server/});
 expect(git.textContent).toContain('git server answered 503');
 expect(screen.getByRole('row',{name:/Runtime log history/}).textContent).toContain('Never');
});

it('says when the installation reports no observations',async()=>{
 serve({...base,ready:false,components:[]});
 render(<AdminStatus/>);
 expect(await screen.findByText('This installation reports no live observations.')).toBeTruthy();
});

it('keeps configured capabilities as installation details',async()=>{
 serve({...base,ready:true,components:[healthy('api','Control-plane API')]});
 render(<AdminStatus/>);
 await screen.findByRole('table',{name:'Component observations'});
 const details=screen.getByRole('region',{name:'Installation details'});
 expect(within(details).getByText('GitHub App').nextSibling?.textContent).toBe('Not configured');
 expect(within(details).getByText('Runtime log history').nextSibling?.textContent).toBe('Not configured');
});

it('refreshes on demand and announces it',async()=>{
 setCSRF('token');
 const calls=serve({...base,ready:false,components:[healthy('api','Control-plane API')]},{...base,ready:true,components:[healthy('api','Control-plane API')]});
 render(<AdminStatus/>);
 fireEvent.click(await screen.findByRole('button',{name:'Refresh observations'}));
 expect(await screen.findByText('Observations refreshed')).toBeTruthy();
 expect(calls.some(c=>c.method==='POST'&&c.url==='/api/admin/status/refresh')).toBe(true);
 expect(await screen.findByText('All components healthy.')).toBeTruthy();
});

it('re-fetches every 30 seconds only while visible',async()=>{
 const calls=serve({...base,ready:true,components:[healthy('api','Control-plane API')]});
 render(<AdminStatus/>);
 await screen.findByRole('table',{name:'Component observations'});
 const gets=()=>calls.filter(c=>c.method==='GET').length;
 const first=gets();
 await act(async()=>{vi.advanceTimersByTime(30_000);});
 await waitFor(()=>expect(gets()).toBe(first+1));
 vi.spyOn(document,'visibilityState','get').mockReturnValue('hidden');
 await act(async()=>{vi.advanceTimersByTime(30_000);await Promise.resolve();});
 expect(gets()).toBe(first+1);
});

it('does not let a visibility reload overtake a refresh in flight',async()=>{
 setCSRF('token');
 const gets:string[]=[];
 let release:()=>void=()=>{};
 const gate=new Promise<void>(r=>{release=r;});
 const json=(b:unknown)=>new Response(JSON.stringify(b),{headers:{'Content-Type':'application/json'}});
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  if(init?.method==='POST'){await gate;return json({...base,ready:true,components:[healthy('api','Control-plane API')]});}
  gets.push(String(path));
  return json({...base,ready:false,components:[healthy('api','Control-plane API')]});
 }));
 render(<AdminStatus/>);
 fireEvent.click(await screen.findByRole('button',{name:'Refresh observations'}));
 const before=gets.length;
 await act(async()=>{document.dispatchEvent(new Event('visibilitychange'));});
 expect(gets.length).toBe(before);
 await act(async()=>{release();});
 expect(await screen.findByText('Observations refreshed')).toBeTruthy();
});

function serveStatuses(...responses:{status:number;body:unknown}[]){
 let i=0;
 vi.stubGlobal('fetch',vi.fn(async()=>{
  const r=responses[Math.min(i++,responses.length-1)];
  return new Response(JSON.stringify(r.body),{status:r.status,headers:{'Content-Type':'application/json'}});
 }));
}
const ok={status:200,body:{...base,ready:true,components:[healthy('api','Control-plane API')]}};

it('invalidates the session when the status request is unauthorised',async()=>{
 serveStatuses({status:401,body:{error:'unauthorised'}});
 render(<AdminStatus/>);
 await waitFor(()=>expect(invalidate).toHaveBeenCalled());
});

it('invalidates the session when a refresh is unauthorised',async()=>{
 setCSRF('token');
 serveStatuses(ok,{status:401,body:{error:'unauthorised'}});
 render(<AdminStatus/>);
 fireEvent.click(await screen.findByRole('button',{name:'Refresh observations'}));
 await waitFor(()=>expect(invalidate).toHaveBeenCalled());
});

it('shows a problem when the first load fails',async()=>{
 serveStatuses({status:500,body:{error:'boom'}});
 render(<AdminStatus/>);
 expect((await screen.findByRole('alert')).textContent).toContain('boom');
});

it('keeps the last result and says so when a later poll fails',async()=>{
 serveStatuses(ok,{status:500,body:{error:'database down'}},ok);
 render(<AdminStatus/>);
 await screen.findByRole('table',{name:'Component observations'});
 await act(async()=>{vi.advanceTimersByTime(30_000);});
 expect((await screen.findByText(/Could not refresh observations/)).textContent).toContain('database down');
 expect(screen.getByRole('table',{name:'Component observations'})).toBeTruthy();
 await act(async()=>{vi.advanceTimersByTime(30_000);});
 await waitFor(()=>expect(screen.queryByText(/Could not refresh observations/)).toBeNull());
});

it('shows the message when a refresh fails',async()=>{
 setCSRF('token');
 serveStatuses(ok,{status:500,body:{error:'refresh broke'}});
 render(<AdminStatus/>);
 fireEvent.click(await screen.findByRole('button',{name:'Refresh observations'}));
 expect((await screen.findByRole('alert')).textContent).toContain('refresh broke');
});

it('re-fetches when the tab becomes visible again',async()=>{
 const calls=serve({...base,ready:true,components:[healthy('api','Control-plane API')]});
 render(<AdminStatus/>);
 await screen.findByRole('table',{name:'Component observations'});
 const first=calls.length;
 await act(async()=>{document.dispatchEvent(new Event('visibilitychange'));});
 await waitFor(()=>expect(calls.length).toBe(first+1));
});
