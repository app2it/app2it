import {afterEach,expect,it,vi} from 'vitest';
import {cleanup,render,screen,within} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {DeploymentChecks} from './Checks';
import {navigation} from '../shared/navigation';
import type {Deployment} from '../api/types';
import {setCSRF} from '../api/client';

afterEach(()=>{setCSRF();cleanup();vi.unstubAllGlobals();vi.restoreAllMocks();});

const base:Deployment={id:'dep_1',project_id:'p',commit_sha:'abcdef1234567890',branch:'main',trigger:'push',status:'CHECKS_FAILED',created_at:'2026-11-15T00:00:00Z'};
const stopped:Deployment={...base,checks:[
 {check:'secrets',result:'blocked',message:'possible secret at server.js:3 (rule aws-access-key).',findings:[{file:'server.js',line:3,rule:'aws-access-key'}]},
 {check:'sign-in',result:'failed',message:'this app has no sign-in.'},
 {check:'owner',result:'passed'},
]};

it('shows each check, its result and its findings, without the matched text',()=>{
 render(<DeploymentChecks slug="shop" deployment={stopped} isAdmin={false}/>);
 const table=screen.getByRole('table',{name:'Deploy check results'});
 const rows=within(table).getAllByRole('row');
 expect(rows).toHaveLength(4);
 expect(rows[1].textContent).toContain('Secrets in the code');
 expect(rows[1].textContent).toContain('Blocked');
 expect(within(rows[1]).getByRole('list',{name:'Findings for Secrets in the code'}).textContent).toContain('server.js:3');
 expect(rows[2].textContent).toContain('Failed (reported)');
 expect(rows[3].textContent).toContain('Passed');
 expect(screen.getByText(/ask a platform admin to override them/)).toBeTruthy();
 expect(screen.queryByRole('button',{name:'Override checks'})).toBeNull();
});

it('renders nothing for a deployment with no checks',()=>{
 const {container}=render(<DeploymentChecks slug="shop" deployment={{...base,status:'READY'}} isAdmin/>);
 expect(container.innerHTML).toBe('');
});

it('shows an earlier override reason',()=>{
 render(<DeploymentChecks slug="shop" deployment={{...base,status:'READY',checks:[{check:'secrets',result:'passed'}],checks_override:'test fixture key'}} isAdmin/>);
 expect(screen.getByText('test fixture key')).toBeTruthy();
 expect(screen.queryByRole('button',{name:'Override checks'})).toBeNull();
});

it('lets an admin override with a reason, then opens the new deployment',async()=>{
 const calls:{url:string;body:string}[]=[];
 vi.stubGlobal('fetch',vi.fn(async(url:string,init?:RequestInit)=>{calls.push({url:String(url),body:String(init?.body)});
  return new Response(JSON.stringify({...base,id:'dep_2',status:'QUEUED'}),{status:202,headers:{'Content-Type':'application/json'}});}));
 setCSRF('csrf');
 const assign=vi.spyOn(navigation,'assign').mockImplementation(()=>{});
 const user=userEvent.setup();
 render(<DeploymentChecks slug="shop" deployment={stopped} isAdmin/>);
 await user.click(screen.getByRole('button',{name:'Override checks'}));
 await user.click(screen.getByRole('button',{name:'Override and deploy'}));
 expect(screen.getByRole('alert').textContent).toContain('Give a reason');
 expect(calls).toHaveLength(0);
 await user.type(screen.getByLabelText('Reason'),'fixture key, not a real secret');
 await user.click(screen.getByRole('button',{name:'Override and deploy'}));
 expect(calls[0].url).toBe('/api/projects/shop/deployments/dep_1/override-checks');
 expect(JSON.parse(calls[0].body)).toEqual({reason:'fixture key, not a real secret'});
 expect(assign).toHaveBeenCalledWith('/console/projects/shop/deployments/dep_2');
});

it('shows a package finding with its version, advisory and fix',()=>{
 const deployment:Deployment={...base,checks:[{check:'dependencies',result:'blocked',message:'lodash 4.17.15 has a critical vulnerability.',findings:[
  {file:'package-lock.json',line:0,rule:'GHSA-aaaa-aaaa-aaaa',package:'lodash',version:'4.17.15',severity:'critical',fixed:'4.17.21'},
  {file:'package-lock.json',line:0,rule:'GHSA-bbbb-bbbb-bbbb',package:'qs',version:'6.7.0',severity:'moderate',dev:true}]}]};
 render(<DeploymentChecks slug="shop" deployment={deployment} isAdmin={false}/>);
 const items=within(screen.getByRole('list',{name:'Findings for Packages'})).getAllByRole('listitem');
 expect(items[0].textContent).toBe('lodash 4.17.15 critical, GHSA-aaaa-aaaa-aaaa, fixed in 4.17.21');
 expect(items[1].textContent).toBe('qs 6.7.0 moderate, development only, GHSA-bbbb-bbbb-bbbb');
 expect(within(items[0]).getByRole('link').getAttribute('href')).toBe('https://osv.dev/vulnerability/GHSA-aaaa-aaaa-aaaa');
});
