import {afterEach,expect,it,vi} from 'vitest';
import {cleanup,render,screen,within} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {AdminInventory} from './Inventory';
import type {AppInventory} from '../api/types';

afterEach(()=>{cleanup();vi.unstubAllGlobals();vi.restoreAllMocks();});

const inventory:AppInventory={people_days:30,apps:[
 {slug:'orphan',name:'Orphan',org_id:'o',needs_owner:true,protected:false,public_allowed:false,people:0,attention:['needs an owner'],created_at:'2026-11-01T00:00:00Z'},
 {slug:'shop',name:'Shop',org_id:'o',org_name:'Default',owner_email:'a@example.test',owner_status:'active',needs_owner:false,protected:false,public_allowed:false,
  live_url:'https://shop.apps.example.com',people:0,latest:{id:'dep_2',status:'CHECKS_FAILED',commit_sha:'abcdef1234567',branch:'main',created_at:'2026-11-14T00:00:00Z'},
  checks_deployment:'dep_2',checks:[{check:'secrets',result:'blocked'},{check:'owner',result:'passed'}],
  attention:['live without sign-in','failed check: secrets','latest deployment CHECKS_FAILED'],created_at:'2026-11-01T00:00:00Z'},
 {slug:'wiki',name:'Wiki',org_id:'o',owner_email:'b@example.test',owner_status:'active',needs_owner:false,protected:true,public_allowed:false,
  live_url:'https://wiki.apps.example.com',people:12,disabled:{reason:'Review',since:'2026-11-14T00:00:00Z',by:'usr_1'},latest:{id:'dep_1',status:'READY',commit_sha:'1234567abcdef',branch:'main',created_at:'2026-11-10T00:00:00Z'},
  checks_deployment:'dep_1',checks:[{check:'secrets',result:'passed'},{check:'sign-in',result:'passed'},{check:'owner',result:'passed'}],attention:[],created_at:'2026-11-01T00:00:00Z'},
]};

function serve(body:unknown){
 const urls:string[]=[];
 vi.stubGlobal('fetch',vi.fn(async(path:string)=>{urls.push(String(path));return new Response(JSON.stringify(body),{headers:{'Content-Type':'application/json'}});}));
 return urls;
}

it('lists every app with owner, sign-in, people, deploys and checks',async()=>{
 const urls=serve(inventory);
 render(<AdminInventory/>);
 const table=await screen.findByRole('table',{name:'App inventory'});
 expect(urls[0]).toBe('/api/admin/apps');
 const rows=within(table).getAllByRole('row');
 expect(rows).toHaveLength(4);
 const shop=rows[2];
 expect(shop.textContent).toContain('a@example.test');
 expect(shop.textContent).toContain('Public');
 expect(shop.textContent).toContain('1 of 2 not passed');
 expect(shop.textContent).toContain('Secrets in the code');
 expect(within(shop).getByRole('link',{name:/not passed/}).getAttribute('href')).toBe('/console/projects/shop/deployments/dep_2');
 const wiki=rows[3];
 expect(wiki.textContent).toContain('Protected');
 expect(wiki.textContent).toContain('Disabled');
 expect(wiki.textContent).toContain('12');
 expect(wiki.textContent).toContain('All 3 passed');
 expect(rows[1].textContent).toContain('needs an owner');
 expect(rows[1].textContent).toContain('Never deployed');
 const summary=screen.getByRole('group',{name:'Summary'});
 expect(summary.textContent).toContain('Live without sign-in1');
 expect(summary.textContent).toContain('Need attention2');
});

it('filters to apps that need attention',async()=>{
 serve(inventory);
 const user=userEvent.setup();
 render(<AdminInventory/>);
 await screen.findByRole('table',{name:'App inventory'});
 await user.click(screen.getByLabelText('Needs attention'));
 expect(within(screen.getByRole('table',{name:'App inventory'})).getAllByRole('row')).toHaveLength(3);
 expect(screen.queryByText('Wiki')).toBeNull();
});
