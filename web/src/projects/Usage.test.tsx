import {afterEach,expect,it,vi} from 'vitest';
import {cleanup,render,screen,within} from '@testing-library/react';
import {ProjectUsage} from './Usage';
import {ProjectPage} from './Projects';
import {navigation} from '../shared/navigation';
import {projectTabs} from './tabs';
import {act} from '@testing-library/react';

afterEach(()=>{history.replaceState(null,'','/');cleanup();vi.unstubAllGlobals();vi.restoreAllMocks();});

const pts=(n:number,v:(i:number)=>number)=>Array.from({length:n},(_,i)=>({at:new Date(Date.UTC(2026,10,3,i)).toISOString(),value:v(i)}));
const report=(over:Record<string,unknown>={})=>({range:'24h',from:'2026-11-02T13:00:00Z',to:'2026-11-03T13:00:00Z',step:'1h',
 traffic:{requests:pts(24,i=>i),requests_next:pts(24,()=>0),errors_5xx:pts(24,i=>i===5?2:0),errors_4xx:pts(24,()=>1),
  totals:{requests:276,requests_next:0,errors_5xx:2,errors_4xx:24,error_rate:2/276,cpu_ms_per_request:12.5,bytes_served:1_500_000}},
 deploys:{count:3,failed:1,failure_rate:1/3,median_build_seconds:42,series:pts(24,i=>i===2?1:0)},...over});

function serve(body:unknown){
 const urls:string[]=[];
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>{urls.push(String(path));return new Response(JSON.stringify(body),{headers:{'Content-Type':'application/json'}});}));
 return urls;
}

it('shows totals and charts with table alternatives',async()=>{
 const urls=serve(report());
 render(<ProjectUsage slug="shop" range="24h"/>);
 expect(await screen.findByText('276')).toBeTruthy();
 expect(urls[0]).toBe('/api/projects/shop/usage?range=24h');
 expect(screen.getByText('0.7%')).toBeTruthy(); // 5xx error rate
 expect(screen.getByText('Finished deployments',{selector:'.eyebrow'}).parentElement?.textContent).toContain('3');
 const table=screen.getByRole('table',{name:'Requests per hour'});
 expect(within(table).getAllByRole('row')).toHaveLength(25); // header + 24
 expect(screen.queryByText(/Estimated cost/)).toBeNull();
});

it('shows the cost estimate when included',async()=>{
 serve(report({cost:{requests_usd:0.0001,cpu_usd:0.002,memory_usd:0.05,total_usd:0.0521,estimate_note:'Estimate from AWS list prices.',
  prices:{requests_per_million:0.3,cpu_per_vcpu_second:0.0000276944,memory_per_gb_second:0.0000036667,source:'aws.amazon.com/lambda/pricing',as_of:'2026-11-03'}}}));
 render(<ProjectUsage slug="shop" range="24h"/>);
 expect(await screen.findByText('Estimated cost')).toBeTruthy();
 expect(screen.getByText('$0.05')).toBeTruthy();
 expect(screen.getByText(/aws.amazon.com\/lambda\/pricing, as of 2026-11-03/)).toBeTruthy();
});

it('explains missing traffic and people',async()=>{
 serve(report({traffic:null,traffic_error:'no deployments yet'}));
 render(<ProjectUsage slug="shop" range="7d"/>);
 expect(await screen.findByText('No live deployment yet.')).toBeTruthy();
 expect(screen.getByText('People are counted for apps with app2it sign-in.')).toBeTruthy();
});

it('shows people for protected apps with the counting start',async()=>{
 serve(report({people:{daily:pts(2,i=>i+1),distinct:3,recorded_since:'2026-11-03T00:00:00Z'}}));
 render(<ProjectUsage slug="shop" range="24h"/>);
 expect(await screen.findByRole('heading',{name:'People'})).toBeTruthy();
 expect(screen.getByText(/Counting started Nov 3, 2026/)).toBeTruthy();
});

it('offers the three ranges as links',async()=>{
 serve(report());
 render(<ProjectUsage slug="shop" range="24h"/>);
 await screen.findByText('276');
 const nav=screen.getByRole('navigation',{name:'Usage range'});
 expect(within(nav).getByRole('link',{name:'Last 24 hours'}).getAttribute('aria-current')).toBe('page');
 expect(within(nav).getByRole('link',{name:'Last 7 days'}).getAttribute('href')).toBe('/console/projects/shop/usage?range=7d');
});

it('shows CloudWatch errors as-is',async()=>{
 serve(report({traffic:null,traffic_error:'CloudWatch is busy; try again shortly'}));
 render(<ProjectUsage slug="shop" range="24h"/>);
 expect(await screen.findByText('Traffic unavailable: CloudWatch is busy; try again shortly.')).toBeTruthy();
});

it('renders missing values as dashes and explains uncounted people',async()=>{
 serve(report({traffic:{...report().traffic,totals:{...report().traffic.totals,error_rate:null,cpu_ms_per_request:null}},
  people:{daily:[],distinct:0,recorded_since:null},deploys:{count:1,failed:0,failure_rate:null,median_build_seconds:null,series:[]}}));
 render(<ProjectUsage slug="shop" range="24h"/>);
 expect(await screen.findByText('No one has signed in during this period.',{exact:false})).toBeTruthy();
 expect(screen.getAllByText('—').length).toBeGreaterThanOrEqual(1);
 expect(screen.getByText(/CPU per request: —/)).toBeTruthy();
});

it('explains an installation without metrics',async()=>{
 serve(report({traffic:null,traffic_error:'not configured'}));
 render(<ProjectUsage slug="shop" range="24h"/>);
 expect(await screen.findByText('This installation does not read app metrics.')).toBeTruthy();
});

it('lists the Usage tab',()=>{ expect(projectTabs.some(t=>t.id==='usage')).toBe(true); });

it('refetches when the range link changes the URL',async()=>{
 const urls:string[]=[];
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>{
  urls.push(String(path));
  const body=String(path).includes('/usage')?report({range:String(path).split('range=')[1]}):
   String(path).endsWith('/shop')?{slug:'shop',name:'Shop',org_id:'org',role:'owner',app_protected:false,status:'ACTIVE'}:[];
  return new Response(JSON.stringify(body),{headers:{'Content-Type':'application/json'}});
 }));
 history.pushState(null,'','/console/projects/shop/usage?range=24h');
 render(<ProjectPage slug="shop" tab="usage" organization="org"/>);
 const nav=await screen.findByRole('navigation',{name:'Usage range'});
 expect(within(nav).getByRole('link',{name:'Last 24 hours'}).getAttribute('aria-current')).toBe('page');
 act(()=>{navigation.assign('/console/projects/shop/usage?range=30d');});
 await vi.waitFor(()=>expect(urls).toContain('/api/projects/shop/usage?range=30d'));
 await vi.waitFor(()=>expect(within(screen.getByRole('navigation',{name:'Usage range'})).getByRole('link',{name:'Last 30 days'}).getAttribute('aria-current')).toBe('page'));
 history.pushState(null,'','/');
});
