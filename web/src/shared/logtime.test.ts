import {expect,it} from 'vitest';
import {localTimes,runtimeLine} from './logtime';

const local=(time:string)=>new Date(time).toTimeString().slice(0,8);

it('shows build log times in the viewer’s time zone',()=>{
 const t='2026-12-30T05:34:07Z';
 expect(localTimes(`${t} # fetching\n\nplain ${t} text\n${t} done`)).toBe(`${local(t)} # fetching\n\nplain ${t} text\n${local(t)} done`);
 expect(localTimes('2026-99-30T05:34:07Z odd')).toBe('2026-99-30T05:34:07Z odd');
});

it('puts the date and time before a runtime line',()=>{
 expect(runtimeLine('2026-12-30T12:34:07Z','listening')).toMatch(/^2026-12-\d\d \d\d:\d\d:07 listening$/);
 expect(runtimeLine('','listening')).toBe('listening');
});
