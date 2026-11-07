import {afterEach,expect,it,vi} from 'vitest';
import {cleanup,fireEvent,render,screen,within} from '@testing-library/react';
import {act} from '@testing-library/react';
import {AdminUsage,OverviewSections} from './Overview';
import {navigation} from '../shared/navigation';

afterEach(()=>{cleanup();vi.unstubAllGlobals();vi.restoreAllMocks();history.replaceState(null,'','/');});

const pts=(n:number,v:(i:number)=>number)=>Array.from({length:n},(_,i)=>({at:new Date(Date.UTC(2026,10,3,i)).toISOString(),value:v(i)}));
const row=(slug:string,requests:number,over:Record<string,unknown>={})=>({slug,name:slug.toUpperCase(),org_id:'o1',org_name:'One',requests,errors_5xx:0,error_rate:requests?0:null,people:null,deployments:1,failed:0,cost_usd:requests/1000,...over});
const overview=(over:Record<string,unknown>={})=>({range:'24h',from:'2026-11-02T13:00:00Z',to:'2026-11-03T13:00:00Z',step:'1h',
 totals:{requests:1300,errors_5xx:20,error_rate:20/1300,people:4,deployments:5,failed:1,cost_usd:1.3,projects_counted:3,projects_total:3},
 requests:pts(24,i=>i*2),projects:[row('busy',1000,{errors_5xx:20,error_rate:0.02,failed:1}),row('mid',300),row('idle',0)],
 attention:[{slug:'busy',name:'BUSY',reason:'failed_deployments',detail:'1 failed deployment(s)'},{slug:'idle',name:'IDLE',reason:'idle',detail:'Live, but no requests in this period'}],...over});

function serve(body:unknown){
 const urls:string[]=[];
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>{urls.push(String(path));return new Response(JSON.stringify(body),{headers:{'Content-Type':'application/json'}});}));
 return urls;
}

it('shows totals, attention and the project table',async()=>{
 const urls=serve(overview());
 render(<OverviewSections path="/api/admin/usage" range="24h" basePath="/console/admin/usage"/>);
 expect(await screen.findByText('1,300')).toBeTruthy();
 expect(urls[0]).toBe('/api/admin/usage?range=24h');
 const attention=screen.getByRole('region',{name:'Needs attention'});
 expect(within(attention).getByRole('link',{name:'IDLE'}).getAttribute('href')).toBe('/console/projects/idle/usage?range=24h');
 expect(within(attention).getByText('Live, but no requests in this period')).toBeTruthy();
 const table=screen.getByRole('table',{name:'Projects'});
 expect(within(table).getAllByRole('row').map(r=>r.querySelector('th')?.textContent)).toContain('BUSY');
 expect(screen.queryByRole('table',{name:'By organization'})).toBeNull();
});

it('sorts the project table by column',async()=>{
 serve(overview());
 render(<OverviewSections path="/api/admin/usage" range="24h" basePath="/console/admin/usage"/>);
 const table=await screen.findByRole('table',{name:'Projects'});
 const order=()=>within(table).getAllByRole('row').slice(1).map(r=>r.querySelector('th')?.textContent);
 const sortOf=(name:RegExp)=>within(table).getByRole('columnheader',{name}).getAttribute('aria-sort');
 expect(order()).toEqual(['BUSY','MID','IDLE']); // requests, descending by default
 fireEvent.click(within(table).getByRole('button',{name:'Project'}));
 expect(order()).toEqual(['BUSY','IDLE','MID']);
 expect(sortOf(/Project/)).toBe('ascending');
 fireEvent.click(within(table).getByRole('button',{name:'Project'}));
 expect(order()).toEqual(['MID','IDLE','BUSY']);
 expect(sortOf(/Project/)).toBe('descending');
 fireEvent.click(within(table).getByRole('button',{name:'Error rate'}));
 expect(sortOf(/Error rate/)).toBe('descending');
 fireEvent.click(within(table).getByRole('button',{name:'Error rate'}));
 expect(sortOf(/Error rate/)).toBe('ascending');
 expect(order()[0]).toBe('IDLE'); // null error rate sorts first
 expect(within(table).getByRole('columnheader',{name:/Error rate/}).textContent).toContain('▲');
});

it('uses the requested heading level and empty text',async()=>{
 serve(overview());
 const {unmount}=render(<OverviewSections path="/api/orgs/one/usage" range="24h" basePath="/x" level={3}/>);
 expect(await screen.findByRole('heading',{level:3,name:'Needs attention'})).toBeTruthy();
 expect(screen.queryByRole('heading',{level:2})).toBeNull();
 unmount();
 serve(overview({projects:[],attention:[],totals:{...overview().totals,projects_total:0,projects_counted:0}}));
 render(<OverviewSections path="/api/orgs/one/usage" range="24h" basePath="/x" emptyText="No projects in this organization."/>);
 expect(await screen.findByText('No projects in this organization.')).toBeTruthy();
});

it('shows a readable message for a failed project report',async()=>{
 serve(overview({projects:[row('broken',0,{traffic_error:'report unavailable'})]}));
 render(<OverviewSections path="/api/admin/usage" range="24h" basePath="/console/admin/usage"/>);
 expect(await screen.findByText('Usage report unavailable.')).toBeTruthy();
});

it('refetches when the range link changes the URL',async()=>{
 const urls=serve(overview());
 history.pushState(null,'','/console/admin/usage?range=24h');
 render(<AdminUsage/>);
 await screen.findByRole('navigation',{name:'Usage range'});
 act(()=>{navigation.assign('/console/admin/usage?range=30d');});
 await vi.waitFor(()=>expect(urls).toContain('/api/admin/usage?range=30d'));
 expect(urls[0]).toBe('/api/admin/usage?range=24h');
});

it('notes partial traffic and empty attention',async()=>{
 serve(overview({totals:{...overview().totals,projects_counted:2,projects_total:3},attention:[]}));
 render(<OverviewSections path="/api/orgs/one/usage" range="7d" basePath="/console/organizations/one/usage"/>);
 expect(await screen.findByText('Traffic from 2 of 3 projects')).toBeTruthy();
 expect(screen.getByText('Nothing needs attention.')).toBeTruthy();
});

it('shows the organization breakdown when present',async()=>{
 serve(overview({by_org:[{org_id:'o1',org_name:'One',projects:3,requests:1300,cost_usd:1.3}]}));
 render(<OverviewSections path="/api/admin/usage" range="24h" basePath="/console/admin/usage"/>);
 const t=await screen.findByRole('table',{name:'By organization'});
 expect(within(t).getByText('One')).toBeTruthy();
});

it('says when the scope has no projects',async()=>{
 serve(overview({projects:[],attention:[],totals:{...overview().totals,requests:0,projects_counted:0,projects_total:0}}));
 render(<OverviewSections path="/api/orgs/one/usage" range="24h" basePath="/console/organizations/one/usage"/>);
 expect(await screen.findByText('No projects in this scope.')).toBeTruthy();
});

it('shows a dash for people when unavailable',async()=>{
 serve(overview({totals:{...overview().totals,people:null}}));
 render(<OverviewSections path="/api/admin/usage" range="24h" basePath="/console/admin/usage"/>);
 const card=within(await screen.findByRole('region',{name:'Totals'})).getByText('People').closest('.usage-card') as HTMLElement;
 expect(within(card).getByText('—')).toBeTruthy();
 expect(within(card).getByText('Distinct, signed in with app2it')).toBeTruthy();
});
