import { Namespace, Context } from "@ory/keto-namespace-types"

class profile_user implements Namespace {}

class tenancy_access implements Namespace {
  related: {
    member: (profile_user | SubjectSet<tenancy_access, "member">)[]
    service: (profile_user | SubjectSet<tenancy_access, "service">)[]
  }
}

class service_opportunities implements Namespace {
  related: {
    owner: profile_user[]
    admin: profile_user[]
    operator: profile_user[]
    viewer: profile_user[]
    moderator: profile_user[]
    member: profile_user[]
    service: (profile_user | tenancy_access)[]

    granted_crawl_operate: (profile_user | service_opportunities)[]
    granted_moderation_manage: (profile_user | service_opportunities)[]
  }

  permits = {
    crawl_operate: (ctx: Context): boolean =>
      this.related.admin.includes(ctx.subject) ||
      this.related.owner.includes(ctx.subject) ||
      this.related.granted_crawl_operate.includes(ctx.subject),

    moderation_manage: (ctx: Context): boolean =>
      this.related.admin.includes(ctx.subject) ||
      this.related.moderator.includes(ctx.subject) ||
      this.related.owner.includes(ctx.subject) ||
      this.related.granted_moderation_manage.includes(ctx.subject),
  }
}
