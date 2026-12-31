export class APIError extends Error { constructor(public status:number, public payload:unknown) { super(typeof payload==='object' && payload!==null && 'error' in payload && typeof payload.error==='string' ? payload.error : `Request failed (${status})`); } }
let csrf:string|undefined;
export function setCSRF(value?:string) { csrf=value; }
export async function request<T>(path:string, options:{method?:string;body?:unknown;file?:Blob;signal?:AbortSignal}={}):Promise<T> {
  if (!/^\/(api|auth)(\/|\?|$)/.test(path) || /[\\\r\n]/.test(path)) throw new Error('Only same-origin API and auth paths are allowed');
  const url=new URL(path,window.location.origin);
  if(url.origin!==window.location.origin || !/^\/(api|auth)(\/|$)/.test(url.pathname)) throw new Error('Invalid API path');
  const method=options.method??'GET';
  const headers:Record<string,string>={Accept:'application/json'};
  if(!['GET','HEAD'].includes(method)) { if(!csrf) throw new Error('Session has no CSRF token'); headers['X-App2it-CSRF']=csrf; }
  if(options.file) headers['Content-Type']='text/html'; else if(options.body!==undefined) headers['Content-Type']='application/json';
  const response=await fetch(path,{method,headers,body:options.file??(options.body===undefined?undefined:JSON.stringify(options.body)),signal:options.signal,credentials:'same-origin',cache:'no-store',redirect:'error'});
  let data:unknown; if(response.status!==204) { try { data=await response.json(); } catch { data=undefined; } }
  if(!response.ok) throw new APIError(response.status,data);
  return data as T;
}
