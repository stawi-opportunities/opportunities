import routes from '../ui/static/_routes.json';

/** True for a path _routes.json keeps away from Functions ("/x/*" or "/x"). */
export function excludedFromFunctions(path: string, exclude: readonly string[] = routes.exclude): boolean {
  return exclude.some((rule) => (rule.endsWith('/*') ? path.startsWith(rule.slice(0, -1)) : path === rule));
}
