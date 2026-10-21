// Line icons from the approved mockup (mockup/app.js). Decorative: hidden from
// assistive technology, so every icon sits beside a visible text label.
const paths = {grid:'M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z',box:'m12 3 9 5v8l-9 5-9-5V8z M3 8l9 5 9-5 M12 13v8',activity:'M3 12h4l3-8 4 16 3-8h4',code:'m8 7-5 5 5 5 m8-10 5 5-5 5 m-3-13-2 20',users:'M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2 M16 3a4 4 0 0 1 0 8 M22 21v-2a4 4 0 0 0-3-3.87 M13 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0',key:'M15 7a5 5 0 1 1-3 9l-7 5H2v-3l7-7a5 5 0 0 1 6-4 M16 7h.01',settings:'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8 M12 2v3 M12 19v3 M2 12h3 M19 12h3 M5 5l2 2 M17 17l2 2 M5 19l2-2 M17 7l2-2',check:'m5 12 4 4L19 6',arrow:'M5 12h14 m-5-5 5 5-5 5',clock:'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18 M12 7v5l3 2',database:'M3 6c0-5 18-5 18 0s-18 5-18 0v12c0 5 18 5 18 0V6 M3 12c0 5 18 5 18 0',shield:'m12 2 8 4v7c0 5-8 9-8 9s-8-4-8-9V6z m-4 10 3 3 5-6',file:'M14 2H4v20h16V8z M14 2v6h6 M8 12h8 M8 16h8',plus:'M12 5v14 M5 12h14',globe:'M21 12a9 9 0 1 0-18 0 9 9 0 0 0 18 0 M3 12h18 M12 3c5 5 5 13 0 18-5-5-5-13 0-18',alert:'m12 3 10 18H2z M12 9v5 M12 17h.01',branch:'M6 3v12a4 4 0 0 0 4 4h8 M6 3a2 2 0 1 0 0 4 2 2 0 0 0 0-4 M18 3v5c0 4-12 4-12 8 M18 3a2 2 0 1 0 0 4 2 2 0 0 0 0-4',menu:'M3 6h18 M3 12h18 M3 18h18'} as const;

export type IconName = keyof typeof paths;

export function Icon({name}: {name: IconName}) {
  return <svg className="icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d={paths[name]}/></svg>;
}
