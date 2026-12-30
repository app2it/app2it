import {afterEach,beforeEach,expect,it,vi} from 'vitest';
import {cleanup,fireEvent,render,screen,waitFor} from '@testing-library/react';
import {setCSRF} from '../api/client';
import {ProtectionBadge} from './ProtectionBadge';
import {AppSignIn} from './AppSignIn';

// jsdom lacks modal dialogs; model open/closed so role queries see them.
beforeEach(()=>{
 HTMLDialogElement.prototype.showModal=function(this:HTMLDialogElement){this.open=true;};
 HTMLDialogElement.prototype.close=function(this:HTMLDialogElement){this.open=false;};
});

afterEach(()=>{cleanup();setCSRF();vi.unstubAllGlobals();vi.restoreAllMocks();});

it('labels protection in text, not colour alone',()=>{
 render(<><ProtectionBadge protected/><ProtectionBadge protected={false}/></>);
 expect(screen.getByText('Protected')).toBeTruthy();
 expect(screen.getByText('Public')).toBeTruthy();
});

type Call={url:string;method:string;body?:unknown};

// policy mocks the app-auth API; each write returns the next state.
function mockAPI(initial:{protected:boolean;public_needs_approval?:boolean;available?:boolean;grants?:unknown[]}){
 setCSRF('token');
 const calls:Call[]=[];
 let state:Record<string,unknown>&{grants:unknown[]}={available:true,grants:[],...initial};
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  const url=String(path),method=init?.method??'GET';
  const body=init?.body?JSON.parse(String(init.body)):undefined;
  calls.push({url,method,body});
  if(url.endsWith('/teams'))return new Response(JSON.stringify([{id:'tm_1',slug:'support',name:'Support'}]));
  if(url.endsWith('/app-auth')&&method==='PUT')state=state.public_needs_approval&&!body.enabled?{...state,public_request:body.reason}:{...state,protected:body.enabled};
  if(url.endsWith('/app-auth/grants')&&method==='POST')state={...state,grants:[...state.grants,{subject_type:body.team?'team':'user',subject_id:'x',role:body.role||'user',name:body.team||body.user,project_id:'prj',created_at:''}]};
  if(url.endsWith('/app-auth/grants')&&method==='DELETE')state={...state,grants:[]};
  return new Response(JSON.stringify(state));
 }));
 return calls;
}

it('protects a public app without confirmation',async()=>{
 const calls=mockAPI({protected:false});
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Protect'}));
 await waitFor(()=>expect(calls.some(c=>c.method==='PUT'&&(c.body as {enabled:boolean}).enabled===true)).toBe(true));
 expect(await screen.findByText(/only the project’s owner and teams/i)).toBeTruthy();
});

it('asks before making an app public, and cancel changes nothing',async()=>{
 const calls=mockAPI({protected:true});
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Make public'}));
 const dialog=await screen.findByRole('dialog',{name:'Make shop public?'});
 expect(dialog.textContent).toMatch(/without signing in/);
 fireEvent.click(screen.getByRole('button',{name:'Cancel'}));
 expect(calls.some(c=>c.method==='PUT')).toBe(false);
 fireEvent.click(screen.getByRole('button',{name:'Make public'}));
 fireEvent.click(await screen.findByRole('button',{name:'Yes, make public'}));
 await waitFor(()=>expect(calls.some(c=>c.method==='PUT'&&(c.body as {enabled:boolean}).enabled===false)).toBe(true));
 const protect=await screen.findByRole('button',{name:'Protect'});
 await waitFor(()=>expect(document.activeElement).toBe(protect));
});

it('adds and removes grants by team or user',async()=>{
 const calls=mockAPI({protected:true});
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 fireEvent.change(await screen.findByLabelText('Grant to'),{target:{value:'user'}});
 fireEvent.change(screen.getByLabelText('User email'),{target:{value:'ana@x.com'}});
 fireEvent.change(screen.getByLabelText('Role'),{target:{value:'admin'}});
 fireEvent.click(screen.getByRole('button',{name:'Grant'}));
 expect(await screen.findByText('ana@x.com')).toBeTruthy();
 expect(calls.find(c=>c.method==='POST')?.body).toEqual({user:'ana@x.com',role:'admin'});
 fireEvent.click(screen.getByRole('button',{name:'Remove ana@x.com (admin)'}));
 await waitFor(()=>expect(calls.find(c=>c.method==='DELETE')?.body).toEqual({user:'ana@x.com',role:'admin'}));
});

it('explains when the installation cannot enforce sign-in',async()=>{
 mockAPI({protected:false,available:false});
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 expect(await screen.findByText(/cannot enforce app2it sign-in/i)).toBeTruthy();
 expect((screen.getByRole('button',{name:'Protect'}) as HTMLButtonElement).disabled).toBe(true);
});

it('keeps the dialog open and shows the server error when making public fails',async()=>{
 setCSRF('token');
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  if(init?.method==='PUT')return new Response(JSON.stringify({error:'conflict happened'}),{status:409});
  return new Response(JSON.stringify({protected:true,available:true,grants:[]}));
 }));
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Make public'}));
 const dialog=await screen.findByRole('dialog',{name:'Make shop public?'});
 fireEvent.click(screen.getByRole('button',{name:'Yes, make public'}));
 await waitFor(()=>expect(dialog.textContent).toMatch(/conflict happened/));
 expect(screen.getByRole('dialog',{name:'Make shop public?'})).toBeTruthy();
});

it('reloads the policy and closes the dialog after a 502',async()=>{
 setCSRF('token');
 let saved=true;
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  if(init?.method==='PUT'){saved=false;return new Response(JSON.stringify({error:'saved; routes are still updating'}),{status:502});}
  return new Response(JSON.stringify({protected:saved,available:true,grants:[]}));
 }));
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Make public'}));
 await screen.findByRole('dialog',{name:'Make shop public?'});
 fireEvent.click(screen.getByRole('button',{name:'Yes, make public'}));
 expect(await screen.findByText('Public')).toBeTruthy();
 expect(screen.getByRole('alert').textContent).toMatch(/routes are still updating/);
 expect(screen.queryByRole('dialog')).toBeNull();
 expect(screen.getByRole('button',{name:'Protect'})).toBeTruthy();
});

it('grants only to users without the organization',async()=>{
 const calls=mockAPI({protected:true});
 render(<AppSignIn slug="shop"/>);
 const kind=await screen.findByLabelText('Grant to') as HTMLSelectElement;
 expect(Array.from(kind.options).map(o=>o.value)).toEqual(['user']);
 fireEvent.change(screen.getByLabelText('User email'),{target:{value:'ana@x.com'}});
 fireEvent.click(screen.getByRole('button',{name:'Grant'}));
 expect(await screen.findByText('ana@x.com')).toBeTruthy();
 expect(calls.find(c=>c.method==='POST')?.body).toEqual({user:'ana@x.com'});
 expect(calls.some(c=>c.url.endsWith('/teams'))).toBe(false);
});

it('moves focus to Make public after protecting',async()=>{
 mockAPI({protected:false});
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Protect'}));
 const makePublic=await screen.findByRole('button',{name:'Make public'});
 await waitFor(()=>expect(document.activeElement).toBe(makePublic));
});

it('keeps focus on the visible control after a 502 on Protect',async()=>{
 setCSRF('token');
 let saved=false;
 vi.stubGlobal('fetch',vi.fn(async(_path:string,init?:RequestInit)=>{
  if(init?.method==='PUT'){saved=true;return new Response(JSON.stringify({error:'saved; routes are still updating'}),{status:502});}
  return new Response(JSON.stringify({protected:saved,available:true,grants:[]}));
 }));
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Protect'}));
 const makePublic=await screen.findByRole('button',{name:'Make public'});
 expect(screen.getByRole('alert').textContent).toMatch(/routes are still updating/);
 await waitFor(()=>expect(document.activeElement).toBe(makePublic));
});

it('suggests roles already in use, plus user and admin',async()=>{
 mockAPI({protected:true,grants:[{subject_type:'user',subject_id:'u1',role:'billing',name:'ana@x.com',project_id:'prj',created_at:''}]});
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 const role=await screen.findByLabelText('Role') as HTMLInputElement;
 const list=document.getElementById(role.getAttribute('list') ?? '') as HTMLDataListElement|null;
 expect(list).toBeTruthy();
 expect(Array.from(list!.options).map(o=>o.value)).toEqual(['admin','billing','user']);
});

it('asks for a reason where making an app public needs approval',async()=>{
 const calls=mockAPI({protected:true,public_needs_approval:true});
 render(<AppSignIn slug="shop" orgSlug="default"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Make public'}));
 const yes=await screen.findByRole('button',{name:'Yes, make public'});
 expect((yes as HTMLButtonElement).disabled).toBe(true);
 fireEvent.change(screen.getByLabelText('Why should it be public?'),{target:{value:' a game '}});
 fireEvent.click(yes);
 expect(await screen.findByText(/Waiting for a platform admin.*a game/)).toBeTruthy();
 expect(calls.find(c=>c.method==='PUT')?.body).toEqual({enabled:false,reason:'a game'});
 expect(screen.queryByRole('dialog')).toBeNull();
 expect(screen.getByRole('button',{name:'Make public'})).toBeTruthy();
});
