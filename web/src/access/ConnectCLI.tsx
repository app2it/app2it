import {CopyButton} from '../shared/CopyButton';

// platformDomain is the domain people type to log in: the console's own host
// without the "api." the installer puts in front of it.
export function platformDomain(host: string): string {
  const name = host.toLowerCase();
  return name.startsWith('api.') ? name.slice(4) : name;
}

function Command({text, label}: {text: string; label: string}) {
  return <div className="command"><pre><code>{text}</code></pre><CopyButton text={text} label={label}/></div>;
}

export function ConnectCLIPage({host = location.host, origin = location.origin}: {host?: string; origin?: string}) {
  const domain = platformDomain(host);
  const login = 'app2it login ' + domain;
  const agent = ['app2it tokens create my-agent --expires 720h', 'export APP2IT_API_URL=' + origin, 'export APP2IT_TOKEN=<the token it prints>'].join('\n');
  return <>
    <div className="pagehead"><div><div className="eyebrow">Workspace</div><h1>Connect the CLI</h1><p>Deploy, check logs and manage projects from your terminal or your agent.</p></div></div>
    <section className="card card-body" aria-labelledby="cli-install">
      <h2 id="cli-install">1. Install the CLI</h2>
      <p>Check whether you already have it with <code>app2it version</code>. If not, ask your platform team how they want you to install it.</p>
    </section>
    <section className="card card-body" aria-labelledby="cli-login">
      <h2 id="cli-login">2. Log in to this instance</h2>
      <p>Your platform domain is <strong>{domain}</strong>. The CLI finds this instance from it, and asks you to approve the sign-in in your browser.</p>
      <Command text={login} label="Copy command"/>
      <p>Then try <code>app2it projects</code>. The CLI remembers this instance until you log in to another.</p>
    </section>
    <section className="card card-body" aria-labelledby="cli-agent">
      <h2 id="cli-agent">3. For an agent or CI</h2>
      <p>An agent can't approve a browser sign-in, so give it its own API token and set two environment variables. Create the token after logging in, and treat it like a password: it's shown once, and acts as you until it expires.</p>
      <Command text={agent} label="Copy commands"/>
      <p>Manage and revoke your tokens on your <a href="/console/account">Account</a> page.</p>
    </section>
  </>;
}
