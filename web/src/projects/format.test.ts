import {expect,it} from 'vitest';
import {activitySubject,activityTitle} from './format';
it('names project activity and its most useful detail',()=>{expect(activityTitle('database.credentials.read')).toBe('Database credentials accessed');expect(activityTitle('future.action')).toBe('future.action');expect(activitySubject({commit:'a'.repeat(40),branch:'main'})).toBe('aaaaaaa · main');expect(activitySubject({keys:'A,B'})).toBe('A, B');expect(activitySubject({team:'ops',role:'viewer'})).toBe('ops · viewer');expect(activitySubject()).toBe('');});
