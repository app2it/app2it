export const navigation = {assign(path: string) { location.assign(path); }};

export function reloadPage() {
  navigation.assign(location.pathname);
}
