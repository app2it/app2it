import {createRoot} from 'react-dom/client';
import {SessionProvider,useSession,loginURL} from './auth/session';
import {Shell} from './layout/Shell';
import './styles.css';
import {ErrorBoundary} from './shared/ErrorBoundary';
function App(){const {state}=useSession();if(state.kind==='ready')return <Shell session={state.session}/>;const titles={loading:'Loading console…',signedout:'Sign in to app2it',expired:'Your session has expired',disabled:'Account disabled',off:'Browser sign-in is not configured',error:'Unable to open console'};return <main className="auth-card"><a className="brand" href="/console/">app2it</a><h1>{titles[state.kind]}</h1>{state.kind==='loading'?<p role="status">Checking your session…</p>:state.kind==='off'?<><p>Use the app2it CLI to access this installation. Ask your platform administrator to configure single sign-on for browser access.</p><pre className="codebox">app2it login --help</pre></>:state.kind==='disabled'?<p>Ask a platform administrator to restore access.</p>:state.kind==='error'?<><p role="alert">{state.message}</p><button onClick={()=>location.reload()}>Try again</button></>:<><p>Continue with your organization’s single sign-on.</p><a className="button primary" href={loginURL()}>Sign in with SSO</a></>}</main>;}
createRoot(document.getElementById('root')!).render(<ErrorBoundary><SessionProvider><App/></SessionProvider></ErrorBoundary>);
