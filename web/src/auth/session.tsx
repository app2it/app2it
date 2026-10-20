import {createContext,useContext,useEffect,useRef,useState,type ReactNode} from 'react';
import {APIError,request,setCSRF} from '../api/client';
import type {Session} from '../api/types';
import {ActivityGate} from './activity';
export type SessionState={kind:'loading'|'signedout'|'disabled'|'off'|'expired'|'error';message?:string}|{kind:'ready';session:Session};
const Context=createContext<{state:SessionState;logout:()=>Promise<void>;invalidate:()=>void}>({state:{kind:'loading'},logout:async()=>{},invalidate:()=>{}});
export function safeReturnTo(path:string) {const url=new URL(path,location.origin);return path.startsWith('/console/') && url.origin===location.origin && url.pathname.startsWith('/console/') && !/[\\\r\n]/.test(path)?path:'/console/';}
export function loginURL() {return '/auth/login?return_to='+encodeURIComponent(safeReturnTo(location.pathname+location.search));}
export function deadline(session:Session){return Math.min(Date.parse(session.idle_expires_at),Date.parse(session.expires_at));}
export function SessionProvider({children}:{children:ReactNode}) {
 const [state,setState]=useState<SessionState>({kind:'loading'}); const activityGate=useRef(new ActivityGate()); const generation=useRef(0); const active=useRef<AbortController|null>(null);
 function clear(kind:'expired'|'signedout'|'disabled'='expired'){generation.current++;active.current?.abort();setCSRF();setState({kind});}
 useEffect(()=>{const controller=new AbortController();active.current=controller;const g=++generation.current;
 (async()=>{try {const config=await request<{sso_enabled:boolean}>('/auth/browser/config',{signal:controller.signal});if(g!==generation.current)return;if(!config.sso_enabled){setState({kind:'off'});return;}const session=await request<Session>('/auth/browser/session',{signal:controller.signal});if(g!==generation.current)return;setCSRF(session.csrf_token);setState({kind:'ready',session});}catch(error){if(g!==generation.current||controller.signal.aborted)return;setState(error instanceof APIError?{kind:error.status===401?'signedout':error.status===403?'disabled':'error',message:error.message}:{kind:'error',message:'Unable to connect. Reload to try again.'});}})();return()=>{generation.current++;controller.abort();setCSRF();};},[]);
 useEffect(()=>{if(state.kind!=='ready')return;const session=state.session;const remaining=deadline(session)-Date.now();if(remaining<=0){clear();return;}const timer=setTimeout(()=>clear(),remaining);const controller=new AbortController();const g=generation.current;let pending=false;
 const activity=(event:Event)=>{if(pending||!activityGate.current.accept(event,document.visibilityState==='visible',Date.now()))return;pending=true;request<Session>('/auth/browser/activity',{method:'POST',signal:controller.signal}).then(next=>{if(g!==generation.current)return;next.expires_at=session.expires_at;setCSRF(next.csrf_token);setState({kind:'ready',session:next});}).catch(error=>{if(g===generation.current&&error instanceof APIError&&(error.status===401||error.status===403))clear(error.status===403?'disabled':'expired');}).finally(()=>{pending=false;});};
 for(const name of ['pointerdown','keydown','scroll'])window.addEventListener(name,activity,{passive:true});return()=>{clearTimeout(timer);controller.abort();for(const name of ['pointerdown','keydown','scroll'])window.removeEventListener(name,activity);};},[state]);
 async function logout(){const operation=request<void>('/auth/logout',{method:'POST'});clear('signedout');try{await operation;}catch{setState({kind:'error',message:'Sign-out could not be confirmed. Close this browser or reload and try again.'});}}
 return <Context.Provider value={{state,logout,invalidate:()=>clear()}}>{children}</Context.Provider>;
}
export function useSession(){return useContext(Context);}
