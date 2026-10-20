import {Component,type ReactNode,type ErrorInfo} from 'react';

export class ErrorBoundary extends Component<{children:ReactNode},{failed:boolean}> {
  state = {failed:false};
  static getDerivedStateFromError() { return {failed:true}; }
  componentDidCatch(_error:Error,_info:ErrorInfo) { /* Keep private response details out of logs. */ }
  render() {
    if(this.state.failed) return <main className="auth-card" role="alert"><h1>Unable to display this page</h1><p>Reload the console to recover your session and try again.</p><button onClick={()=>location.reload()}>Reload console</button><a className="button" href="/console/">Go to projects</a></main>;
    return this.props.children;
  }
}
