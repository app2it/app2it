import {afterEach,expect,it} from 'vitest';
import {cleanup,render,screen,within} from '@testing-library/react';
import {DeploymentTasks} from './Tasks';

afterEach(cleanup);

it('shows each task, its result and the app\'s answer',()=>{
 render(<DeploymentTasks runs={[
  {id:'1',task:'migrate',started_at:'2026-12-31T10:00:00Z',finished_at:'2026-12-31T10:00:03Z',http_status:200,output:'applied 2 migrations'},
  {id:'2',task:'warm',started_at:'2026-12-31T10:00:03Z',finished_at:'2026-12-31T10:00:04Z',http_status:500,error:'the app answered 500'},
  {id:'3',task:'index',started_at:'2026-12-31T10:00:04Z'},
 ]}/>);
 const rows=within(screen.getByRole('table',{name:'Deploy task results'})).getAllByRole('row');
 expect(rows[1].textContent).toContain('Succeeded');
 expect(rows[1].textContent).toContain('applied 2 migrations');
 expect(rows[2].textContent).toContain('the app answered 500');
 expect(rows[3].textContent).toContain('Running');
});

it('renders nothing without tasks',()=>{
 const {container}=render(<DeploymentTasks/>);
 expect(container.innerHTML).toBe('');
});
