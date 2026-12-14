export type Group = { group_id:string; name:string; revision:number; members:Record<string,string>; grants:Record<string,string> }
export type Invitation = {project_id:string;member_id:string;role:string;change_id?:string;pending?:string}
export type Project = {project_id:string;name:string;is_owner?:boolean}
export function projectOwnership(rows: Project[]) {
  return { owned: rows.filter(row => row.is_owner === true), incomplete: rows.some(row => typeof row.is_owner !== 'boolean') }
}
export const labels:Record<string,string>={reader:'可查看',editor:'可编辑',creator:'创建和编辑项目',none:'无权限'}
export function permissionSources(groups:Group[], invitations:Invitation[], project:string, member:string, skipGroup='', dropDirect=false) {
  const sources:string[]=[]
  let role='none'
  for (const group of groups) {
    if (group.group_id===skipGroup) continue
    const ceiling=group.grants[project], assigned=group.members[member]
    if(!['reader','editor'].includes(ceiling)||!['reader','editor','creator'].includes(assigned)) continue
    const allowed=ceiling==='editor'&&assigned!=='reader'?'editor':'reader'
    sources.push(group.name+' · '+labels[allowed])
    if(role==='none'||allowed==='editor') role=allowed
  }
  const direct=invitations.find(i=>i.project_id===project&&i.member_id===member)
  if (!dropDirect && direct && ['reader','editor'].includes(direct.role)) {
    if(role==='none'||direct.role==='editor')role=direct.role
    sources.push('直接邀请 · '+labels[direct.role])
  }
  return { role, sources }
}
export function departureRequest(group:Group,member:string,entries:Invitation[],selected:string[]) {
  const revoke:Record<string,string>={}
  for (const id of selected) {
    const entry=entries.find(i=>i.member_id===member&&i.project_id===id)
    if (!entry||entry.pending||!['reader','editor'].includes(entry.role))throw Error('请刷新后核对直接邀请。')
    revoke[id]=entry.role
  }
  return { action:'member',group_id:group.group_id,revision:group.revision,member_id:member,role:'none',...(selected.length?{revoke}:{}) }
}

// Preview only projects managed by this actor. A grant through a different
// group or an independent invitation must not disappear with this membership.
export function departureImpact(group:Group, groups:Group[], projects:Project[], entries:Invitation[], member:string, selected:string[], actor:string) {
  if (!member || member===actor || !group.members[member])return []
  const direct = new Map(entries.filter(i=>i.member_id===member).map(i=>[i.project_id,i]))
  const removed = new Set(selected)
  return projects.flatMap(project=>{
    const id=project.project_id
    const invitation=direct.get(id)
    if(project.is_owner !== true || (!group.grants[id]&&!invitation))return []
    const revokeAllowed=!!invitation && !invitation.pending && ['reader','editor'].includes(invitation.role)
    const before=permissionSources(groups,entries,id,member)
    const after=permissionSources(groups,entries,id,member,group.group_id,revokeAllowed&&removed.has(id))
    return [{project,invitation,revokeAllowed,before,after}]
  })
}
