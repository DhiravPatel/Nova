// Package broker is the Engine Broker: the only part that speaks with the
// container engine, after the guard has checked the final settings.
//
// To read it in one go: engine.go (finding the engine, versions, requests),
// containers.go (what is read), act.go (what is changed), logs.go (streams),
// plan.go (what people choose, as settings of the engine), make.go, replace.go
// and remove.go (making, exchanging and removing), try.go (health checks),
// shell.go (a shell inside), databases.go (installing databases), copies.go (their copies), exec.go
// (programs inside a container), release*.go (building and running releases),
// images.go and registries.go (images, sign-in, building for people), volumes.go
// (with the tool that looks into them, looker/), networks.go, stacks.go
// (Compose stacks, after internal/compose has read the files), clean.go, and
// guard/ (the rules). There is no operation that passes a path, a body or
// a query of the caller on to the engine.
package broker

import (
	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/release"
)

// Register adds the operations. This list is closed.
func Register(r *ops.Registry) { register(r, here()) }

func register(r *ops.Registry, b *broker) {
	ops.Handle(r, api.OpLook, b.look)
	ops.Stream(r, api.OpEvents, b.events)
	ops.Handle(r, api.OpList, b.list)
	ops.Handle(r, api.OpInspect, b.inspect)
	ops.Handle(r, api.OpChanges, b.changes)
	ops.Handle(r, api.OpReveal, b.reveal)
	ops.Handle(r, api.OpAct, b.act)
	ops.Stream(r, api.OpLogs, b.logs)
	ops.Stream(r, api.OpLogSearch, b.logSearch)
	ops.Handle(r, api.OpLogAround, b.logAround)
	ops.Handle(r, api.OpDescribe, b.describe)
	ops.Stream(r, api.OpFetch, b.fetchImage)
	ops.Handle(r, api.OpMake, b.make)
	ops.Handle(r, api.OpPlan, b.plan)
	ops.Handle(r, api.OpReplace, b.replace)
	ops.Handle(r, api.OpSwap, b.swap)
	ops.Handle(r, api.OpLimits, b.limits)
	ops.Handle(r, api.OpHolds, b.holds)
	ops.Handle(r, api.OpRemove, b.remove)
	ops.Stream(r, api.OpSave, b.save)
	ops.Stream(r, api.OpTry, b.try)
	ops.Stream(r, api.OpShell, b.shell)
	ops.Handle(r, api.OpDbOffer, b.dbOffer)
	ops.Handle(r, api.OpDbLook, b.dbLook)
	ops.Stream(r, api.OpDbInstall, b.dbInstall)
	ops.Handle(r, api.OpDbRemove, b.dbRemove)
	ops.Stream(r, api.OpDbDump, b.dbDump)
	ops.Stream(r, api.OpDbLoad, b.dbLoad)

	ops.Handle(r, api.OpImages, b.images)
	ops.Handle(r, api.OpImageLook, b.imageLook)
	ops.Handle(r, api.OpImageLayers, b.imageLayers)
	ops.Stream(r, api.OpImagePull, b.imagePull)
	ops.Stream(r, api.OpImagePush, b.imagePush)
	ops.Stream(r, api.OpImageMake, b.imageMake)
	ops.Handle(r, api.OpImageName, b.imageName)
	ops.Handle(r, api.OpImageDrop, b.imageDrop)
	ops.Handle(r, api.OpLogin, b.login)
	ops.Handle(r, api.OpVolumes, b.volumesList)
	ops.Handle(r, api.OpVolumeSee, b.volumeSee)
	ops.Handle(r, api.OpVolumeMake, b.volumeMake)
	ops.Handle(r, api.OpVolumeDrop, b.volumeDrop)
	ops.Handle(r, api.OpVolumeCopy, b.volumeCopy)
	ops.Handle(r, api.OpVolumeFiles, b.volumeFiles)
	ops.Stream(r, api.OpVolumeRead, b.volumeRead)
	ops.Stream(r, api.OpVolumeWrite, b.volumeWrite)
	ops.Handle(r, api.OpVolumeClosed, b.volumeClose)
	ops.Stream(r, api.OpVolumePack, b.volumePack)
	ops.Stream(r, api.OpVolumeUnpack, b.volumeUnpack)
	ops.Handle(r, api.OpNetworks, b.networksList)
	ops.Handle(r, api.OpNetworkMake, b.networkMake)
	ops.Handle(r, api.OpNetworkDrop, b.networkDrop)
	ops.Handle(r, api.OpNetworkJoin, b.networkJoin)
	ops.Handle(r, api.OpNetworkTest, b.networkTest)
	ops.Handle(r, api.OpNetworkWay, b.networkWay)
	ops.Handle(r, api.OpStacks, b.stacksList)
	ops.Handle(r, api.OpStackPlan, b.stackPlan)
	ops.Stream(r, api.OpStackApply, b.stackApply)
	ops.Handle(r, api.OpStackRemove, b.stackRemove)
	ops.Handle(r, api.OpCleanLook, b.cleanLook)
	ops.Handle(r, api.OpClean, b.clean)

	ops.Stream(r, release.OpImageBuild, b.imageBuild)
	ops.Stream(r, release.OpImageFetch, b.imageFetch)
	ops.Handle(r, release.OpImageStart, b.releaseStart)
	ops.Handle(r, release.OpImageStop, b.releaseStop)
	ops.Handle(r, release.OpImageStates, b.releaseStates)
	ops.Stream(r, release.OpImageOnce, b.releaseOnce)
	ops.Handle(r, release.OpImageRemove, b.imageRemove)
	ops.Handle(r, release.OpImageUsage, b.imageUsage)
	ops.Handle(r, release.OpVolumes, b.keptRemove)
}
