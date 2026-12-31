import type {TaskRun} from '../api/types';
import {duration} from './format';

// DeploymentTasks shows the deploy tasks that ran before a release went live.
export function DeploymentTasks({runs}: {runs?: TaskRun[]}) {
  if (!runs || runs.length === 0) return null;
  return <section className="card" aria-labelledby="tasks-title">
    <div className="card-head"><h2 id="tasks-title">Deploy tasks</h2></div>
    <div className="table-wrap"><table><caption className="sr-only">Deploy task results</caption>
      <thead><tr><th scope="col">Task</th><th scope="col">Result</th><th scope="col">Duration</th><th scope="col">Answer</th></tr></thead>
      <tbody>{runs.map(run => <tr key={run.id}>
        <th scope="row">{run.task}</th>
        <td>{!run.finished_at ? <span className="badge">Running</span> : run.error ? <><span className="badge bad">Failed</span><small>{run.error}</small></> : <span className="badge good">Succeeded</span>}</td>
        <td>{run.finished_at ? duration(run.started_at, run.finished_at) : '—'}</td>
        <td>{run.output ? <pre className="codebox">{run.output}</pre> : '—'}</td>
      </tr>)}</tbody>
    </table></div>
  </section>;
}
