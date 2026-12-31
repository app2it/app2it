import {afterEach,beforeEach,expect,it,vi} from 'vitest';
import {cleanup,render,screen,waitFor,within} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {setCSRF} from '../api/client';
import {navigation} from '../shared/navigation';
import type {Project} from '../api/types';
import {ProjectPage} from './Projects';

afterEach(()=>{cleanup();setCSRF();vi.unstubAllGlobals();vi.restoreAllMocks();});
beforeEach(()=>{vi.spyOn(navigation,'assign').mockImplementation(()=>{});});

const shop:Project={id:'prj',name:'Shop',slug:'shop',org_id:'org',default_branch:'main',database_enabled:false,git_url:'https://git.example/shop.git',role:'maintainer',created_at:'2026-10-01T00:00:00Z',live_url:'https://shop.apps.example.com'};
const caps={databases:false,github:false,preview_links:false,jobs:false,runtime_history:false};
const out={reason:'New prices',since:'2026-12-31T10:00:00Z',by:'usr_1'};

function serve(project:Project,refuse?:string){
 setCSRF('token');
 const writes:{url:string;method:string;body?:unknown}[]=[];
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  const url=String(path),method=init?.method??'GET';
  if(method!=='GET'){
   writes.push({url,method,body:init?.body?JSON.parse(String(init.body)):undefined});
   return refuse?new Response(JSON.stringify({error:refuse}),{status:403}):new Response(JSON.stringify(project));
  }
  if(url.endsWith('/capabilities'))return new Response(JSON.stringify(caps));
  if(url.endsWith('/deployments'))return new Response('[]');
  return new Response(JSON.stringify(project));
 }));
 return writes;
}
const open=(tab:'settings'|'logs'|'access'='settings')=>render(<ProjectPage slug="shop" tab={tab} organization="org"/>);

it('starts maintenance with a reason and a time',async()=>{
 const writes=serve(shop),user=userEvent.setup();
 open();
 const form=await screen.findByRole('form',{name:'Start maintenance'});
 const start=within(form).getByRole('button',{name:'Start maintenance'}) as HTMLButtonElement;
 expect(start.disabled).toBe(true);
 await user.type(within(form).getByLabelText('Reason'),' New prices ');
 const back=within(form).getByLabelText('Expected back (optional)');
 await user.type(back,'2030-01-05T09:30');
 await user.click(start);
 await waitFor(()=>expect(navigation.assign).toHaveBeenCalled());
 expect(writes).toEqual([{url:'/api/projects/shop/maintenance',method:'POST',body:{reason:'New prices',back_at:new Date('2030-01-05T09:30').toISOString()}}]);
});

it('says on every section that the app is in maintenance, and ends it',async()=>{
 const writes=serve({...shop,maintenance:out}),user=userEvent.setup();
 open('logs');
 expect((await screen.findByRole('region',{name:'Maintenance'})).textContent).toContain('New prices');
 expect(screen.getByText('In maintenance')).toBeTruthy();
 expect(screen.queryByText('Live')).toBeNull();
 cleanup();
 open();
 await user.click(await screen.findByRole('button',{name:'End maintenance'}));
 await waitFor(()=>expect(writes).toEqual([{url:'/api/projects/shop/maintenance',method:'DELETE',body:undefined}]));
});

it('asks before disabling, and shows a refusal',async()=>{
 const writes=serve(shop,'not allowed'),user=userEvent.setup();
 open();
 await user.type(await screen.findByLabelText('Reason for disabling'),'Owner left');
 await user.click(screen.getByRole('button',{name:'Disable app…'}));
 expect(writes).toEqual([]);
 await user.click(within(screen.getByRole('dialog')).getByRole('button',{name:'Yes, disable app'}));
 expect((await screen.findByRole('alert')).textContent).toBe('not allowed');
 expect(writes).toEqual([{url:'/api/projects/shop/disable',method:'POST',body:{reason:'Owner left'}}]);
 expect(navigation.assign).not.toHaveBeenCalled();
});

it('enables a disabled app, unless a platform admin disabled it',async()=>{
 const writes=serve({...shop,disabled:out}),user=userEvent.setup();
 open();
 expect(await screen.findByText('Disabled',{selector:'.badge'})).toBeTruthy();
 await user.click(screen.getByRole('button',{name:'Enable app'}));
 await waitFor(()=>expect(writes).toEqual([{url:'/api/projects/shop/enable',method:'POST',body:undefined}]));
 cleanup();
 serve({...shop,maintenance:out,disabled:{...out,by_admin:true}});
 open();
 expect(await screen.findByText(/Only a platform admin can enable it again/)).toBeTruthy();
 expect(screen.queryByRole('button',{name:'Enable app'})).toBeNull();
 expect(screen.getByRole('region',{name:'Maintenance'}).textContent).toContain('Once the app is enabled');
});

it('gives pages the controls on Access, and builders none',async()=>{
 serve({...shop,kind:'page'});
 open('access');
 expect(await screen.findByRole('button',{name:'Disable page…'})).toBeTruthy();
 cleanup();
 serve({...shop,role:'builder',maintenance:out});
 open();
 expect(await screen.findByRole('region',{name:'Maintenance'})).toBeTruthy();
 expect(screen.queryByRole('button',{name:/maintenance|disable/i})).toBeNull();
});
