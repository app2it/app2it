import {afterEach,expect,it,vi} from 'vitest';
import {act,cleanup,render,screen,waitFor} from '@testing-library/react';
import {useResource} from './Resource';
function Probe({path}:{path:string}){const {data}=useResource<{name:string}>(path);return <span>{data?.name??'Loading'}</span>;}
afterEach(()=>{cleanup();vi.unstubAllGlobals();});
it('does not restore an old organization response after switching',async()=>{
 let resolveOld!:(r:Response)=>void;
 vi.stubGlobal('fetch',vi.fn().mockImplementationOnce(()=>new Promise(resolve=>{resolveOld=resolve;})).mockResolvedValueOnce(new Response(JSON.stringify({name:'Current organization'}))));
 const view=render(<Probe path="/api/orgs/old"/>);
 await waitFor(()=>expect(resolveOld).toBeDefined());
 view.rerender(<Probe path="/api/orgs/current"/>);
 await screen.findByText('Current organization');
 await act(async()=>{resolveOld(new Response(JSON.stringify({name:'Private stale organization'})));});
 expect(screen.getByText('Current organization')).toBeTruthy();
 expect(screen.queryByText('Private stale organization')).toBeNull();
});
