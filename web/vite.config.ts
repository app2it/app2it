import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
export default defineConfig({base:'/console/',plugins:[react()],server:{host:'127.0.0.1',proxy:{'/api':{target:'http://127.0.0.1:4000',changeOrigin:false},'/auth':{target:'http://127.0.0.1:4000',changeOrigin:false}}},test:{environment:'jsdom',restoreMocks:true,include:['src/**/*.test.ts','src/**/*.test.tsx']}});
