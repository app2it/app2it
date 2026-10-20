import {useEffect,useState} from 'react';
import {APIError,request} from '../api/client';
import {useSession} from '../auth/session';
export function useResource<T>(path:string){const [result,setResult]=useState<{path:string;data?:T;error?:Error}>({path});const {invalidate}=useSession();useEffect(()=>{let live=true;const controller=new AbortController();setResult({path});request<T>(path,{signal:controller.signal}).then(data=>{if(live)setResult({path,data});}).catch(error=>{if(!live)return;if(error instanceof APIError&&error.status===401){invalidate();return;}setResult({path,error});});return()=>{live=false;controller.abort();};},[path]);return result.path===path?result:{path};}
export function Problem({error}:{error:Error}){const status=error instanceof APIError?error.status:0;return <section role="alert" className="card card-body"><h2>{status===403?'Access denied':status===404?'Not found':'Unable to load'}</h2><p>{error.message}</p><button onClick={()=>location.reload()}>Reload</button></section>;}
export function Loading(){return <p role="status">Loading…</p>;}
