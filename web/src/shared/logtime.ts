const stamp = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ(?= )/gm;

// clock is a time of day in the viewer's time zone, or the text unchanged if
// it isn't a time.
function clock(time: string): string {
  const at = new Date(time);
  return Number.isNaN(at.getTime()) ? time : [at.getHours(), at.getMinutes(), at.getSeconds()].map(n => String(n).padStart(2, '0')).join(':');
}

// localTimes shows a build log's line times, stored in UTC, as local ones.
export function localTimes(log: string): string {
  return log.replace(stamp, clock);
}

// runtimeLine is an app's log line with its local date and time. Runtime logs
// can span days.
export function runtimeLine(time: string, message: string): string {
  const at = new Date(time);
  if (Number.isNaN(at.getTime())) return message;
  const date = [at.getFullYear(), at.getMonth() + 1, at.getDate()].map(n => String(n).padStart(2, '0')).join('-');
  return `${date} ${clock(time)} ${message}`;
}
