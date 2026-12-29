import {afterEach,expect,it,vi} from 'vitest';
import {cleanup,render,screen,within} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {setCSRF} from '../api/client';
import {AdminAudit,AdminUsers} from './Admin';

vi.mock('../shared/navigation',()=>({reloadPage:vi.fn()}));
afterEach(()=>{cleanup();setCSRF();vi.unstubAllGlobals();vi.restoreAllMocks();});

function serve(body:unknown){
 const calls:{path:string;init?:RequestInit}[]=[];
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{calls.push({path:String(path),init});return new Response(JSON.stringify(body),{headers:{'Content-Type':'application/json'}});}));
 return calls;
}
const users=[
 {id:'usr_1',email:'ada@example.test',name:'Ada',status:'active',project_count:1},
 {id:'usr_2',email:'bob@example.test',name:'Bob',status:'deleted',project_count:0},
 {id:'usr_3',email:'erased user (usr_3)',name:'',status:'erased',project_count:0},
];

it('erases a deleted user only after their address is typed',async()=>{
 setCSRF('csrf');
 const calls=serve(users);
 const user=userEvent.setup();
 render(<AdminUsers/>);
 expect(within(await screen.findByRole('table',{name:'Users'})).getAllByRole('row')).toHaveLength(2);
 const gone=screen.getByRole('table',{name:'Deleted users'});
 expect(within(gone).getAllByRole('button')).toHaveLength(1);
 await user.click(within(gone).getByRole('button',{name:'Erase bob@example.test'}));
 const dialog=screen.getByRole('dialog',{name:'Erase bob@example.test'});
 const confirm=within(dialog).getByRole<HTMLButtonElement>('button',{name:'Erase for good'});
 expect(confirm.disabled).toBe(true);
 await user.type(within(dialog).getByLabelText(/to confirm/),'bob@example.test');
 await user.click(confirm);
 const post=calls.find(call=>call.init?.method==='POST');
 expect(post?.path).toBe('/api/admin/users/usr_2/erase');
 expect(JSON.parse(String(post?.init?.body))).toEqual({confirm:'bob@example.test'});
});

it('shows names in the audit log, and the ID where there is none',async()=>{
 serve([{seq:1,action:'user.disable',actor:'ada@example.test',names:{usr_2:'bob@example.test'},target_type:'user',target_id:'usr_2',time:'2026-12-01T00:00:00Z'},
  {seq:2,action:'project.removed',actor:'app2it',target_type:'project',target_id:'prj_1',time:'2026-12-01T00:00:00Z'},
  {seq:3,action:'user.erase',actor:'ada@example.test',names:{usr_3:'erased user (usr_3)'},target_type:'user',target_id:'usr_3',time:'2026-12-01T00:00:00Z'}]);
 render(<AdminAudit/>);
 const rows=within(await screen.findByRole('table',{name:'Audit events'})).getAllByRole('row');
 expect(rows[1].textContent).toContain('ada@example.testuser bob@example.test');
 expect(rows[2].textContent).toContain('app2itproject prj_1');
 expect(rows[3].textContent).toContain('ada@example.testerased user (usr_3)');
});
