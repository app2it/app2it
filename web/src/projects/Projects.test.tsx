import {afterEach,expect,it,vi} from 'vitest';
import {cleanup,fireEvent,render,screen,waitFor,within} from '@testing-library/react';
import {setCSRF} from '../api/client';
import {DeploymentDetail,ProjectPage,Projects,deploymentTarget,navigation,shortCommit} from './Projects';

afterEach(()=>{cleanup();setCSRF();vi.unstubAllGlobals();vi.restoreAllMocks();});

it('shortens a commit and names deployment traffic',()=>{
 expect(shortCommit('abcdef1234567890')).toBe('abcdef1');
 expect(shortCommit('not-a-sha')).toBe('not-a-sha');
 expect(deploymentTarget(undefined)).toBe('Live');
 expect(deploymentTarget('next')).toBe('No traffic');
 expect(deploymentTarget('preview')).toBe('Preview');
});

it('shows deployments from the API and hides build logs',async()=>{
 const project={id:'prj',name:'Lantern',slug:'lantern',org_id:'org',default_branch:'main',database_enabled:false,git_url:'https://git.example/lantern.git',role:'viewer',created_at:'2026-10-01T00:00:00Z'};
 const deployment={id:'dep_1',project_id:'prj',commit_sha:'abcdef1234567890',branch:'main',trigger:'push',status:'FAILED',target:'next',created_at:'2026-10-19T06:00:00Z',error_message:'build failed',build_log:'secret compiler output'};
 const variables=[{key:'PUBLIC_URL',value:'https://lantern.example',secret:false,for:'both'},{key:'DATABASE_URL',value:'postgres://secret',secret:true}];
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>{
  const url=String(path);
  if(url.endsWith('/deployments'))return new Response(JSON.stringify([deployment]));
  if(url.endsWith('/env'))return new Response(JSON.stringify(variables));
  return new Response(JSON.stringify(project));
 }));
 render(<ProjectPage slug="lantern" tab="deployments" organization="org"/>);
 expect(await screen.findByRole('heading',{name:'Deployments'})).toBeTruthy();
 expect(screen.getByRole('link',{name:'abcdef1'}).getAttribute('href')).toBe('/console/projects/lantern/deployments/dep_1');
 expect(screen.getByText('FAILED')).toBeTruthy();
 expect(screen.getByText('build failed')).toBeTruthy();
 expect(screen.getByText('No traffic')).toBeTruthy();
 expect(screen.queryByText('secret compiler output')).toBeNull();
 expect(screen.queryByRole('button',{name:/deploy|promote|rollback|save/i})).toBeNull();
 expect(screen.queryByRole('link',{name:'Deploy'})).toBeNull();
 cleanup();
 render(<ProjectPage slug="lantern" tab="environment" organization="org"/>);
 expect(await screen.findByText('PUBLIC_URL')).toBeTruthy();
 expect(screen.getByText('https://lantern.example')).toBeTruthy();
 expect(screen.getByText('Hidden')).toBeTruthy();
 expect(screen.queryByText('postgres://secret')).toBeNull();
 expect(screen.queryByRole('button',{name:/deploy|promote|rollback|save/i})).toBeNull();
});

it('shows a deployment build log as text and runtime history from the API',async()=>{
 const project={id:'prj',name:'Lantern',slug:'lantern',org_id:'org',default_branch:'main',database_enabled:false,git_url:'https://git.example/lantern.git',role:'viewer',created_at:'2026-10-01T00:00:00Z'};
 const deployment={id:'dep_1',commit_sha:'abcdef1234567890',branch:'main',trigger:'push',status:'FAILED',target:'live',created_at:'2026-10-19T06:00:00Z',error_message:'build failed',build_log:'<script>alert(1)</script>'};
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>{
  const url=String(path);
  if(url.endsWith('/logs/history'))return new Response(JSON.stringify({events:[{id:1,time:'2026-10-19T06:01:00Z',source:'app',message:'listening on 8080'}]}));
  if(url.endsWith('/deployments/dep_1'))return new Response(JSON.stringify(deployment));
  return new Response(JSON.stringify(project));
 }));
 render(<DeploymentDetail slug="lantern" id="dep_1" organization="org"/>);
 expect(await screen.findByRole('heading',{name:'Build log'})).toBeTruthy();
 expect(screen.getByText('<script>alert(1)</script>')).toBeTruthy();
 expect(document.querySelector('script')).toBeNull();
 expect(await screen.findByText(/^2026-10-(18|19|20) [\d:]+ listening on 8080$/)).toBeTruthy();
 expect(screen.queryByRole('button',{name:/promote|rollback/i})).toBeNull();
});

const harbor=[{id:'org_harbor',slug:'harbor',name:'Harbor'}];
function createdProject(slug:string){return {id:'prj_new',name:'Signal',slug,org_id:'org_harbor',default_branch:'main',database_enabled:false,git_url:'https://git.example/'+slug+'.git',role:'owner',created_at:'2026-10-19T00:00:00Z'};}

it('creates a project in the selected organization and keeps the typed name after a conflict',async()=>{
 setCSRF('csrf-value');
 const assign=vi.spyOn(navigation,'assign').mockImplementation(()=>{});
 const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>{
  if(init?.method==='POST')return new Response(JSON.stringify({error:'slug "signal" is already taken; choose another (--slug in the CLI)'}),{status:409,headers:{'Content-Type':'application/json'}});
  return new Response('[]');
 });
 vi.stubGlobal('fetch',fetcher);
 render(<Projects organization="org_harbor" organizations={harbor}/>);
 await screen.findByRole('heading',{name:'No projects yet'});
 expect(screen.getByText('Create a project, then push your code with the CLI.')).toBeTruthy();
 fireEvent.click(screen.getByRole('button',{name:'Create project'}));
 fireEvent.change(screen.getByLabelText('Project name'),{target:{value:'Signal'}});
 fireEvent.click(screen.getByRole('button',{name:'Create project'}));
 expect((await screen.findByRole('alert')).textContent).toContain('slug "signal" is already taken');
 expect((screen.getByLabelText('Project name') as HTMLInputElement).value).toBe('Signal');
 expect(assign).not.toHaveBeenCalled();
 const post=fetcher.mock.calls.find(call=>call[1]?.method==='POST');
 expect(post?.[0]).toBe('/api/projects');
 expect(JSON.parse(String(post?.[1]?.body))).toEqual({name:'Signal',org:'harbor'});
 expect(post?.[1]?.headers).toMatchObject({'X-App2it-CSRF':'csrf-value'});
 fetcher.mockImplementation(async(_path:string,init?:RequestInit)=>{
  if(init?.method==='POST')return new Response(JSON.stringify(createdProject('signal-2')),{status:201});
  return new Response('[]');
 });
 fireEvent.change(screen.getByLabelText('Project slug'),{target:{value:'signal-2'}});
 fireEvent.click(screen.getByRole('button',{name:'Create project'}));
 await waitFor(()=>expect(assign).toHaveBeenCalledWith('/console/projects/signal-2'));
 const retry=fetcher.mock.calls.filter(call=>call[1]?.method==='POST').at(-1);
 expect(JSON.parse(String(retry?.[1]?.body))).toEqual({name:'Signal',slug:'signal-2',org:'harbor'});
});

it('asks which organization to use when all organizations are selected',async()=>{
 setCSRF('csrf-value');
 vi.stubGlobal('fetch',vi.fn(async()=>new Response('[]')));
 render(<Projects organization="" organizations={[...harbor,{id:'org_pier',slug:'pier',name:'Pier'}]}/>);
 await screen.findByRole('heading',{name:'Projects'});
 fireEvent.click(screen.getByRole('button',{name:'Create project'}));
 const organization=screen.getByLabelText('Project organization');
 expect((organization as HTMLSelectElement).required).toBe(true);
 fireEvent.change(screen.getByLabelText('Project name'),{target:{value:'Signal'}});
 fireEvent.submit(screen.getByRole('form',{name:'Create a project'}));
 expect((await screen.findByRole('alert')).textContent).toBe('Choose an organization.');
 expect((organization as HTMLSelectElement).value).toBe('');
});

const ownerProject={id:'prj',name:'Lantern',slug:'lantern',org_id:'org_harbor',default_branch:'main',database_enabled:false,git_url:'https://git.example/lantern.git',role:'owner',created_at:'2026-10-01T00:00:00Z',manual_deploy:false,verify_first:false};
function json(body:unknown,status=200){return new Response(JSON.stringify(body),{status,headers:{'Content-Type':'application/json'}});}
function ownerPage(url:string,project=ownerProject,deployments:unknown[]=[]){
 if(url.endsWith('/deployments'))return json(deployments);
 if(url.endsWith('/env'))return json([{key:'PUBLIC_URL',value:'https://lantern.example',secret:false,for:'both'},{key:'SECRET_TOKEN',value:'super-secret-value',secret:true,for:'app'}]);
 if(url.endsWith('/capabilities'))return json({databases:false,github:false,preview_links:false,jobs:false,runtime_history:true});
 if(url.endsWith('/api/orgs'))return json([{id:'org_harbor',slug:'harbor',name:'Harbor',role:'owner'}]);
 if(url.endsWith('/app-auth'))return json({protected:false,available:true,grants:[]});
 if(url.endsWith('/access'))return json([{team:'viewers',role:'viewer'}]);
 if(url.endsWith('/teams'))return json([{id:'team_viewers',slug:'viewers',name:'Viewers'}]);
 if(url.endsWith('/previews'))return json([{branch:'feature/login',database:'own'}]);
 if(url.endsWith('/jobs'))return json({jobs:[],runs:[]});
 if(url.endsWith('/tasks'))return json({tasks:[],runs:[]});
 return json(project);
}

it('deploys one no-traffic commit and keeps a refused deploy on the page',async()=>{
 setCSRF('csrf-value');
 const assign=vi.spyOn(navigation,'assign').mockImplementation(()=>{});
 const posts:unknown[]=[];
 let release:((response:Response)=>void)|undefined;
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  const url=String(path);
  if(init?.method==='POST'&&url.endsWith('/deployments')){
   posts.push(JSON.parse(String(init.body)));
   if(posts.length===1)return new Promise<Response>(resolve=>{release=resolve;});
   return json({error:'duplicate'},409);
  }
  return ownerPage(url);
 }));
 const tab=async(name:'database'|'settings'|'previews'|'jobs'|'environment'|'access',text:string)=>{
  cleanup();
  render(<ProjectPage slug="lantern" tab={name} organization="org_harbor"/>);
  expect(await screen.findByText(text)).toBeTruthy();
 };
 await tab('database','This installation does not provision databases.');
 expect(screen.queryByRole('button',{name:'Create database'})).toBeNull();
 await tab('settings','This installation has no GitHub App configured.');
 expect(screen.queryByRole('button',{name:'Connect GitHub'})).toBeNull();
 await tab('previews','Private links are not available on this installation.');
 expect(screen.queryByRole('button',{name:'Create preview link'})).toBeNull();
 expect(screen.getByText('feature/login · own database')).toBeTruthy();
 await tab('jobs','This installation does not run jobs.');
 expect(screen.queryByRole('button',{name:'Run job'})).toBeNull();
 await tab('environment','Hidden');
 expect(screen.queryByText('super-secret-value')).toBeNull();
 await tab('access','viewers · viewer');
 cleanup();
 render(<ProjectPage slug="lantern" tab="deployments" organization="org_harbor"/>);
 const form=await screen.findByRole('form',{name:'Deploy a commit'});
 fireEvent.change(screen.getByLabelText('Commit'),{target:{value:'a'.repeat(40)}});
 fireEvent.click(screen.getByRole('checkbox',{name:'No traffic'}));
 fireEvent.submit(form);
 fireEvent.submit(form);
 await waitFor(()=>expect(posts).toEqual([{ref:'a'.repeat(40),no_traffic:true}]));
 expect((screen.getByRole('button',{name:'Deploying…'}) as HTMLButtonElement).disabled).toBe(true);
 release!(json({id:'dep_new'},202));
 await waitFor(()=>expect(assign).toHaveBeenCalledWith(location.pathname));
});

it('promotes and rolls back through the server and shows a refusal',async()=>{
 setCSRF('csrf-value');
 vi.spyOn(navigation,'assign').mockImplementation(()=>{});
 const calls:{url:string;body:unknown}[]=[];
 const next={id:'dep_b',commit_sha:'b'.repeat(40),branch:'',trigger:'manual',status:'READY',target:'next',created_at:'2026-10-19T06:00:00Z'};
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  const url=String(path);
  if(init?.method==='POST'){calls.push({url,body:JSON.parse(String(init.body))});return json({error:'nothing is waiting to be promoted'},409);}
  return ownerPage(url,ownerProject,[next]);
 }));
 render(<ProjectPage slug="lantern" tab="deployments" organization="org_harbor"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Promote'}));
 expect(screen.getByRole('heading',{name:'Promote lantern'}).textContent).toContain('Promote lantern');
 expect(screen.getByText('Promote bbbbbbb of lantern from no traffic to live.')).toBeTruthy();
 fireEvent.click(screen.getByRole('button',{name:'Promote lantern'}));
 await waitFor(()=>expect(calls.some(call=>call.url.endsWith('/promote')&&JSON.stringify(call.body)==='{}')).toBe(true));
 expect((await screen.findByRole('alert')).textContent).toContain('nothing is waiting to be promoted');
 expect((screen.getByRole('button',{name:'Promote lantern'}) as HTMLButtonElement).disabled).toBe(false);
 fireEvent.click(screen.getByRole('button',{name:'Cancel'}));
 fireEvent.click(screen.getByRole('button',{name:'Roll back'}));
 fireEvent.change(screen.getByLabelText('Deployment to restore'),{target:{value:'dep_a'}});
 fireEvent.click(screen.getByRole('button',{name:'Roll back lantern'}));
 await waitFor(()=>expect(calls.some(call=>call.url.endsWith('/rollback')&&JSON.stringify(call.body)==='{"deployment_id":"dep_a"}')).toBe(true));
});

it('saves settings without clearing the root directory and withholds a database URL until reveal',async()=>{
 setCSRF('csrf-value');
 const assign=vi.spyOn(navigation,'assign').mockImplementation(()=>{});
 const bodies:unknown[]=[];
 const database={engine:'aurora-postgresql',host:'db.internal',port:5432,db_name:'lantern',db_user:'lantern',connection_url:'postgres://lantern:s3cret@db.internal/lantern'};
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  const url=String(path);
  if(init?.method==='PATCH'){bodies.push(JSON.parse(String(init.body)));return json(ownerProject);}
  if(url.includes('include=connection_url'))return json(database);
  if(url.endsWith('/database'))return json({...database,connection_url:undefined});
  if(url.endsWith('/capabilities'))return json({databases:true,github:false,preview_links:false,jobs:false,runtime_history:true});
  return ownerPage(url);
 }));
 render(<ProjectPage slug="lantern" tab="database" organization="org_harbor"/>);
 expect(await screen.findByText('db.internal')).toBeTruthy();
 expect(screen.queryByText('postgres://lantern:s3cret@db.internal/lantern')).toBeNull();
 fireEvent.click(screen.getByRole('button',{name:'Show connection URL'}));
 expect(await screen.findByText('postgres://lantern:s3cret@db.internal/lantern')).toBeTruthy();
 cleanup();
 render(<ProjectPage slug="lantern" tab="settings" organization="org_harbor"/>);
 fireEvent.click(await screen.findByRole('checkbox',{name:'Verify first'}));
 fireEvent.submit(screen.getByRole('form',{name:'Project settings'}));
 await waitFor(()=>expect(bodies).toEqual([{manual_deploy:false,verify_first:true}]));
 expect(assign).toHaveBeenCalled();
});

it('keeps deploy and settings controls off a builder and a viewer',async()=>{
 const page=async(role:string,tab:'deployments'|'environment'|'settings'|'access')=>{
  cleanup();
  vi.stubGlobal('fetch',vi.fn(async(path:string)=>ownerPage(String(path),{...ownerProject,role})));
  render(<ProjectPage slug="lantern" tab={tab} organization="org_harbor"/>);
  await screen.findByRole('heading',{name:'Lantern'});
 };
 await page('builder','deployments');
 expect(await screen.findByRole('button',{name:'Deploy'})).toBeTruthy();
 await page('builder','environment');
 expect(await screen.findByRole('button',{name:'Save variable'})).toBeTruthy();
 await page('builder','settings');
 expect(screen.queryByRole('button',{name:'Save settings'})).toBeNull();
 await page('builder','access');
 expect(screen.queryByRole('button',{name:'Grant access'})).toBeNull();
 await page('viewer','deployments');
 expect(screen.queryByRole('button',{name:'Deploy'})).toBeNull();
 expect(screen.queryByRole('link',{name:'Deploy'})).toBeNull();
 await page('viewer','environment');
 expect(screen.queryByRole('button',{name:'Save variable'})).toBeNull();
});

it('does not offer project creation from the admin inventory or without an organization',async()=>{
 vi.stubGlobal('fetch',vi.fn(async()=>new Response('[]')));
 const {rerender}=render(<Projects admin organization="" organizations={harbor}/>);
 await screen.findByRole('heading',{name:'All projects'});
 expect(screen.queryByRole('button',{name:'Create project'})).toBeNull();
 rerender(<Projects organization="" organizations={[]}/>);
 await screen.findByRole('heading',{name:'No projects yet'});
 expect(screen.queryByRole('button',{name:'Create project'})).toBeNull();
 expect(screen.getByText('Create a project from your local application using the app2it CLI.')).toBeTruthy();
});

it('shows protection to members and the App sign-in card to owners',async()=>{
 const base={id:'prj',name:'Shop',slug:'shop',org_id:'org',default_branch:'main',database_enabled:false,git_url:'g',created_at:'2026-10-01T00:00:00Z',app_protected:true};
 let role='viewer';
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>{
  const url=String(path);
  if(url.endsWith('/app-auth'))return new Response(JSON.stringify({protected:true,available:true,grants:[]}));
  if(url.endsWith('/api/orgs'))return new Response(JSON.stringify([{id:'org',slug:'default',name:'Default'}]));
  if(url.endsWith('/teams')||url.endsWith('/access')||url.endsWith('/deployments'))return new Response('[]');
  if(url.endsWith('/capabilities'))return new Response('{}');
  return new Response(JSON.stringify({...base,role}));
 }));
 render(<ProjectPage slug="shop" tab="access" organization="org"/>);
 expect(await screen.findByText('Protected')).toBeTruthy();
 expect(screen.queryByRole('heading',{name:'App sign-in'})).toBeNull();
 cleanup();
 role='owner';
 render(<ProjectPage slug="shop" tab="access" organization="org"/>);
 expect(await screen.findByRole('heading',{name:'App sign-in'})).toBeTruthy();
 expect(screen.getByRole('heading',{name:'Console access'})).toBeTruthy();
});

it('keeps the header badge in step with the App sign-in card',async()=>{
 setCSRF('token');
 const project={id:'prj',name:'Shop',slug:'shop',org_id:'org',default_branch:'main',database_enabled:false,git_url:'g',created_at:'2026-10-01T00:00:00Z',app_protected:false,role:'owner'};
 let isProtected=false;
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  const url=String(path);
  if(url.endsWith('/app-auth')){
   if(init?.method==='PUT')isProtected=JSON.parse(String(init.body)).enabled;
   return new Response(JSON.stringify({protected:isProtected,available:true,grants:[]}));
  }
  if(url.endsWith('/api/orgs'))return new Response(JSON.stringify([{id:'org',slug:'default',name:'Default'}]));
  if(url.endsWith('/teams')||url.endsWith('/access')||url.endsWith('/deployments'))return new Response('[]');
  if(url.endsWith('/capabilities'))return new Response('{}');
  return new Response(JSON.stringify(project));
 }));
 const {container}=render(<ProjectPage slug="shop" tab="access" organization="org"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Protect'}));
 const header=container.querySelector('header') as HTMLElement;
 await waitFor(()=>expect(within(header).getByText('Protected')).toBeTruthy());
 expect(within(header).queryByText('Public')).toBeNull();
});

it('shows App sign-in to an owner outside the organization',async()=>{
 const project={id:'prj',name:'Shop',slug:'shop',org_id:'org_other',default_branch:'main',database_enabled:false,git_url:'g',created_at:'2026-10-01T00:00:00Z',app_protected:true,role:'owner'};
 const urls:string[]=[];
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>{
  const url=String(path);
  urls.push(url);
  if(url.endsWith('/app-auth'))return new Response(JSON.stringify({protected:true,available:true,grants:[]}));
  if(url.endsWith('/api/orgs'))return new Response(JSON.stringify([{id:'org',slug:'default',name:'Default'}]));
  if(url.endsWith('/teams')||url.endsWith('/access')||url.endsWith('/deployments'))return new Response('[]');
  if(url.endsWith('/capabilities'))return new Response('{}');
  return new Response(JSON.stringify(project));
 }));
 render(<ProjectPage slug="shop" tab="access" organization=""/>);
 expect(await screen.findByRole('heading',{name:'App sign-in'})).toBeTruthy();
 const kind=await screen.findByLabelText('Grant to') as HTMLSelectElement;
 expect(Array.from(kind.options).map(o=>o.value)).toEqual(['user']);
 expect(urls.some(u=>u.endsWith('/teams'))).toBe(false);
});

it('loads the organization list once for both access cards',async()=>{
 const urls:string[]=[];
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>{urls.push(String(path));return ownerPage(String(path));}));
 render(<ProjectPage slug="lantern" tab="access" organization="org_harbor"/>);
 expect(await screen.findByText('viewers · viewer')).toBeTruthy();
 expect(await screen.findByRole('heading',{name:'App sign-in'})).toBeTruthy();
 await screen.findByLabelText('Team',{selector:'#app-grant-team'});
 expect(urls.filter(u=>u.endsWith('/api/orgs'))).toHaveLength(1);
});

it('says what the repository must contain, and confirms an older GitHub connection',async()=>{
 setCSRF('csrf-value');
 const assign=vi.spyOn(navigation,'assign').mockImplementation(()=>{});
 const puts:unknown[]=[];
 let project:typeof ownerProject&{github_repo?:string;github_confirmed?:boolean;root_dir?:string}={...ownerProject,root_dir:'apps/web'};
 let answer=()=>json({error:'acme/shop has to name this project first.'},409);
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  const url=String(path);
  if(init?.method==='PUT'&&url.endsWith('/github')){puts.push(JSON.parse(String(init.body)));return answer();}
  if(url.endsWith('/capabilities'))return json({databases:false,github:true,preview_links:false,jobs:false,runtime_history:true});
  return ownerPage(url,project);
 }));
 render(<ProjectPage slug="lantern" tab="settings" organization="org_harbor"/>);
 const form=await screen.findByRole('form',{name:'Connect GitHub'});
 expect(form.textContent).toContain('apps/web/app2it.toml');
 expect(form.textContent).toContain('projects = ["prj"]');
 fireEvent.change(screen.getByLabelText('Repository'),{target:{value:'acme/shop'}});
 fireEvent.submit(form);
 expect((await screen.findByRole('alert')).textContent).toContain('has to name this project first');
 cleanup();
 project={...ownerProject,github_repo:'acme/old'};
 answer=()=>json({...project,github_confirmed:true});
 render(<ProjectPage slug="lantern" tab="settings" organization="org_harbor"/>);
 fireEvent.click(await screen.findByRole('button',{name:'Confirm connection'}));
 await waitFor(()=>expect(assign).toHaveBeenCalled());
 expect(puts).toEqual([{repo:'acme/shop'},{repo:'acme/old'}]);
 cleanup();
 project={...ownerProject,github_repo:'acme/old',github_confirmed:true};
 render(<ProjectPage slug="lantern" tab="settings" organization="org_harbor"/>);
 await screen.findByText('Connected repository: acme/old');
 expect(screen.queryByRole('form',{name:'Connect GitHub'})).toBeNull();
});

it('says where each variable goes and sends the choice',async()=>{
 setCSRF('csrf-token');
 const project={id:'prj',name:'Lantern',slug:'lantern',org_id:'org',default_branch:'main',database_enabled:false,git_url:'https://git.example/lantern.git',role:'builder',created_at:'2026-10-01T00:00:00Z'};
 const sent:unknown[]=[];
 vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
  if(init?.method==='POST'){sent.push(JSON.parse(String(init.body)));return new Response(JSON.stringify({error:'stop here'}),{status:400});}
  if(String(path).endsWith('/env'))return new Response(JSON.stringify([{key:'NPM_TOKEN',secret:true,for:'build'}]));
  return new Response(JSON.stringify(project));
 }));
 render(<ProjectPage slug="lantern" tab="environment" organization="org"/>);
 const target=await screen.findByLabelText('Used by') as HTMLSelectElement;
 expect(within(screen.getByRole('table')).getByText('Build only')).toBeTruthy();
 expect(target.value).toBe('both');
 fireEvent.click(screen.getByLabelText('Secret'));
 expect(target.value).toBe('app');
 fireEvent.change(screen.getByLabelText('Key'),{target:{value:'NPM_TOKEN'}});
 expect(target.value).toBe('build');
 fireEvent.change(target,{target:{value:'both'}});
 fireEvent.change(screen.getByLabelText('Value'),{target:{value:'x'}});
 fireEvent.click(screen.getByRole('button',{name:'Save variable'}));
 await waitFor(()=>expect(sent.length).toBe(1));
 expect(sent).toEqual([[{key:'NPM_TOKEN',value:'x',secret:true,for:'both'}]]);
});
