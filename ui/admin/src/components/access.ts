import { createContext, useContext } from "react";

/**
 * What the signed-in operator may use: "admin" (owners and admins of the
 * Stawi CV partition) sees everything; "moderator" sees only Posts to review.
 */
export type AdminAccess = "admin" | "moderator";

/** The access a token's roles give, or null for none. */
export function accessFromRoles(roles: readonly string[]): AdminAccess | null {
  if (roles.includes("admin") || roles.includes("owner")) return "admin";
  if (roles.includes("moderator")) return "moderator";
  return null;
}

export const AccessContext = createContext<AdminAccess>("admin");

export function useAccess(): AdminAccess {
  return useContext(AccessContext);
}

/** Where a moderator works: the held free posts. */
export const POSTS_TO_REVIEW = "/jobs?review=posts";
