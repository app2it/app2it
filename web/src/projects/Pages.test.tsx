import {afterEach,beforeEach,expect,it,vi} from 'vitest';
import {cleanup,fireEvent,render,screen,waitFor,within} from '@testing-library/react';
import {setCSRF} from '../api/client';
import {maxPageBytes,pageName} from './Pages';
import {DeploymentDetail,ProjectPage,Projects,navigation} from './Projects';

const harbor=[{id:'org_harbor',slug:'harbor',name:'Harbor'}];
const caps={databases:true,github:true,preview_links:true,jobs:true,runtime_history:true,pages:true,public_needs_reason:true};
const page={id:'prj_p',kind:'page',name:'report',slug:'report',org_id:'org_harbor',default_branch:'main',database_enabled:false,role:'owner',created_at:'2026-12-30T00:00:00Z',app_protected:true,live_url:'https://report.example.test'};
const version=(id:string,status:string,more={})=>({id,project_id:'prj_p',commit_sha:id+'0000000',branch:'',trigger:'publish',status,created_at:'2026-12-30T10:0'+id+':00Z',triggered_by_email:'ada@example.test',...more});
const versions=[version('4','CHECKS_FAILED',{error_message:'deploy checks failed: secrets'}),version('3','READY',{trigger:'rollback'}),version('2','FAILED',{error_message:'the upload was interrupted'}),version('1','READY')];
const json=(body:unknown,status=200)=>new Response(JSON.stringify(body),{status,headers:{'Content-Type':'application/json'}});
const file=(name:string,size?:number)=>{const f=new File(['<h1>Hi</h1>'],name,{type:'text/html'});if(size)Object.defineProperty(f,'size',{value:size});return f;};

function api(routes:Record<string,()=>Response>={}){
 const fetcher=vi.fn(async(path:string,init?:RequestInit)=>{
  const key=(init?.method??'GET')+' '+path;
  for(const [route,answer] of Object.entries(routes))if(key.startsWith(route))return answer();
  if(path.endsWith('/capabilities'))return json(caps);
  if(path.endsWith('/deployments'))return json(versions);
  if(path.endsWith('/api/projects/report'))return json(page);
  return json([]);
 });
 vi.stubGlobal('fetch',fetcher);
 return fetcher;
}

beforeEach(()=>setCSRF('csrf'));
afterEach(()=>{cleanup();setCSRF();vi.unstubAllGlobals();vi.restoreAllMocks();});

it('names a page after its file, as the CLI does',()=>{
 expect(pageName('Sales Report.html')).toBe('sales-report');
 expect(pageName('a.b.html')).toBe('a-b');
 expect(pageName('日本.html')).toBe('');
});

async function openForm(){
 render(<Projects organization="org_harbor" organizations={harbor}/>);
 fireEvent.click(await screen.findByRole('button',{name:'New page'}));
 return screen.getByRole('form',{name:'New page'});
}

it('publishes a new private page from a file',async()=>{
 const assign=vi.spyOn(navigation,'assign').mockImplementation(()=>{});
 const fetcher=api({'PUT /api/pages/':()=>json({project:page,created:true},201)});
 const form=await openForm();
 const chosen=file('Sales Report.html');
 fireEvent.change(within(form).getByLabelText('HTML file'),{target:{files:[chosen]}});
 expect((within(form).getByLabelText('Name') as HTMLInputElement).value).toBe('sales-report');
 expect(within(form).getByText(/Only you can open it at first/)).toBeTruthy();
 fireEvent.submit(form);
 await waitFor(()=>expect(assign).toHaveBeenCalledWith('/console/projects/report'));
 const [path,init]=fetcher.mock.calls.find(call=>call[1]?.method==='PUT')!;
 expect(path).toBe('/api/pages/sales-report?org=harbor&new=1');
 expect(init!.body).toBe(chosen);
 expect(init!.headers).toMatchObject({'Content-Type':'text/html','X-App2it-CSRF':'csrf'});
});

it('asks for a reason before requesting a public page',async()=>{
 vi.spyOn(navigation,'assign').mockImplementation(()=>{});
 const fetcher=api({'PUT /api/pages/':()=>json({project:page,created:true},201)});
 const form=await openForm();
 fireEvent.change(within(form).getByLabelText('HTML file'),{target:{files:[file('menu.html')]}});
 fireEvent.click(within(form).getByLabelText('Anyone with the link can open it'));
 fireEvent.submit(form);
 expect((await within(form).findByRole('alert')).textContent).toBe('Say why the page should be public.');
 fireEvent.change(within(form).getByLabelText('Why should it be public?'),{target:{value:'Lunch menu'}});
 fireEvent.submit(form);
 await waitFor(()=>expect(fetcher.mock.calls.some(call=>String(call[0]).endsWith('&public=1&reason=Lunch+menu'))).toBe(true));
});

it('refuses a large file without uploading it and shows why the server refused one',async()=>{
 const fetcher=api({'PUT /api/pages/':()=>json({error:"the file doesn't look like HTML"},422)});
 const form=await openForm();
 const input=within(form).getByLabelText('HTML file');
 fireEvent.change(input,{target:{files:[file('big.html',maxPageBytes+1)]}});
 fireEvent.submit(form);
 expect((await within(form).findByRole('alert')).textContent).toMatch(/up to 10 MB/);
 expect(fetcher.mock.calls.some(call=>call[1]?.method==='PUT')).toBe(false);
 fireEvent.change(input,{target:{files:[file('notes.html')]}});
 fireEvent.submit(form);
 expect(await within(form).findByText("the file doesn't look like HTML")).toBeTruthy();
});

it('hides New page where pages are not set up',async()=>{
 api({'GET /api/capabilities':()=>json({...caps,pages:false})});
 render(<Projects organization="org_harbor" organizations={harbor}/>);
 await screen.findByText('No projects yet');
 expect(screen.queryByRole('button',{name:'New page'})).toBeNull();
});

it('shows a page with its own sections and reports its kind',async()=>{
 api();
 const onKind=vi.fn();
 render(<ProjectPage slug="report" tab="overview" organization="org_harbor" onKind={onKind}/>);
 const tabs=await screen.findByRole('navigation',{name:'Project sections'});
 expect(within(tabs).getAllByRole('link').map(link=>link.textContent)).toEqual(['Overview','Versions','Access']);
 expect(onKind).toHaveBeenCalledWith('report','page');
 expect(screen.getByRole('link',{name:/Open page/})).toBeTruthy();
 expect(screen.queryByRole('link',{name:'Deploy'})).toBeNull();
 expect(screen.getByText(/People who sign in and have access/)).toBeTruthy();
});

it('lists refused files with the reason and restores an earlier version',async()=>{
 const fetcher=api({'POST /api/projects/report/rollback':()=>json({error:'stop here'},409)});
 render(<ProjectPage slug="report" tab="deployments" organization="org_harbor"/>);
 const rows=(await screen.findAllByRole('row')).slice(1);
 expect(rows.map(row=>within(row).getAllByRole('cell')[0].textContent)).toEqual([
  'Stopped by a checkdeploy checks failed: secrets','Live now','Not publishedthe upload was interrupted','Earlier version']);
 const buttons=screen.getAllByRole('button',{name:/^Restore the version/});
 expect(buttons).toHaveLength(1);
 fireEvent.click(buttons[0]);
 fireEvent.click(screen.getByRole('button',{name:'Restore version'}));
 expect(await screen.findByText('stop here')).toBeTruthy();
 const call=fetcher.mock.calls.find(item=>item[1]?.method==='POST')!;
 expect(JSON.parse(String(call[1]!.body))).toEqual({deployment_id:'1'});
});

it('shows a version report without runtime logs or an override',async()=>{
 const refused={...versions[0],checks:[{check:'secrets',result:'blocked',message:'possible secret at page.html:3'}],build_log:'2026-12-30T10:04:00Z # nothing was published\n'};
 const fetcher=api({'GET /api/projects/report/deployments/4':()=>json(refused)});
 render(<DeploymentDetail slug="report" id="4" organization="org_harbor"/>);
 expect(await screen.findByRole('heading',{name:'Report'})).toBeTruthy();
 expect(screen.getByText(/# nothing was published/)).toBeTruthy();
 expect(screen.getByText(/publish the file again/)).toBeTruthy();
 expect(screen.queryByRole('button',{name:'Override checks'})).toBeNull();
 expect(fetcher.mock.calls.some(call=>String(call[0]).includes('/logs'))).toBe(false);
});

it('explains that an app section does not exist for a page',async()=>{
 api();
 render(<ProjectPage slug="report" tab="environment" organization="org_harbor"/>);
 expect(await screen.findByRole('heading',{name:'Not available for pages'})).toBeTruthy();
});
