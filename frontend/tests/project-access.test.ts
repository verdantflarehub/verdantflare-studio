import assert from 'node:assert/strict'
import test from 'node:test'
import {projectOwnership,permissionSources,departureRequest,departureImpact} from '../src/platform/projectAccess.ts'
const studio={group_id:'studio',revision:3,name:'制片',members:{a:'creator',b:'reader'},grants:{film:'editor',series:'reader'}}
const sound={group_id:'sound',revision:4,name:'声音',members:{a:'reader'},grants:{film:'editor'}}
const direct={project_id:'film',member_id:'a',role:'editor'}
const groups=[studio,sound]
test('sharing limits each source independently',()=>{
 assert.equal(permissionSources(groups,[],'series','a').role,'reader')
 assert.equal(permissionSources(groups,[],'film','b').role,'reader')
 assert.equal(permissionSources(groups,[],'film','a').role,'editor')
 assert.equal(permissionSources(groups,[],'film','a','studio').role,'reader')
 assert.equal(permissionSources(groups,[],'series','a','studio').role,'none')
})
test('leaving a group keeps the invitation unless explicitly selected',()=>{
 assert.equal(permissionSources(groups,[direct],'film','a','studio').role,'editor')
 const after=permissionSources(groups,[direct],'film','a','studio',true)
 assert.deepEqual(after,{role:'reader',sources:['声音 · 可查看']})
 assert.deepEqual(departureRequest(studio,'a',[direct],[]),{group_id:'studio',revision:3,member_id:'a',action:'member',role:'none'})
 assert.deepEqual(departureRequest(studio,'a',[direct],['film']).revoke,{film:'editor'})
})
test('pending invitations and invitations for another member are never bundled',()=>{
 assert.throws(()=>departureRequest(studio,'a',[{...direct,pending:'none'}],['film']))
 assert.throws(()=>departureRequest(studio,'b',[direct],['film']))
 assert.throws(()=>departureRequest(studio,'a',[direct],['other']))
})
test('direct and inherited access survive independently and do not grant creation',()=>{
 assert.deepEqual(permissionSources([],[direct],'film','a'),{role:'editor',sources:['直接邀请 · 可编辑']})
 assert.equal(permissionSources(groups,[direct],'film','c').role,'none')
 assert.equal(permissionSources([{...studio,members:{a:'owner'}}],[],'film','a').role,'none')
})

test('departure previews include inherited-only losses, other grants, and independent invitations',()=>{
 const projects=['film','series','short','other','unused'].map(id=>({project_id:id,name:id,is_owner:id!=='other'}))
 const independent={...direct,project_id:'short',role:'reader'}
 const entries=[direct,independent,{...direct,project_id:'other'}]
 const preview=(ids:string[])=>departureImpact(studio,groups,projects,entries,'a',ids,'manager')
 const rows=preview([])
 assert.deepEqual(rows.map(r=>[r.project.name,r.before.role,r.after.role,r.revokeAllowed]),[
   ['film','editor','editor',true],['series','reader','none',false],['short','reader','reader',true]
 ])
 assert.deepEqual(preview(['film','short']).map(r=>r.after.role),['reader','none','none'])
 assert.deepEqual(preview(['film'])[0].after.sources,['声音 · 可查看'])
 assert.deepEqual(departureImpact(studio,groups,projects,entries,'a',[],'a'),[])
 assert.deepEqual(departureImpact(studio,groups,projects,entries,'absent',[],'manager'),[])
})
test('pending invitations stay visible and are not counted as withdrawn',()=>{
 const [entry]=departureImpact(studio,groups,[{name:'Film',project_id:'film',is_owner:true}],[{...direct,pending:'none'}],'a',['film'],'manager')
 assert.equal(entry.revokeAllowed,false)
 assert.equal(entry.after.role,'editor')
})

test('sharing trusts explicit project ownership independently of deletion rights',()=>{
 const owner={project_id:'film',name:'film',is_owner:true,can_delete:false}
 const editor={project_id:'series',name:'series',is_owner:false,can_delete:true}
 const legacy={project_id:'old',name:'old',can_delete:true}
 assert.deepEqual(projectOwnership([owner,editor,legacy]),{owned:[owner],incomplete:true})
 assert.deepEqual(projectOwnership([owner,editor]),{owned:[owner],incomplete:false})
 assert.deepEqual(projectOwnership([]),{owned:[],incomplete:false})
})
