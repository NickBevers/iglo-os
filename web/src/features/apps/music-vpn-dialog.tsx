import {
    AlertDialog,
    AlertDialogAction,
    AlertDialogCancel,
    AlertDialogContent,
    AlertDialogDescription,
    AlertDialogFooter,
    AlertDialogHeader,
    AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import type { MusicJob } from '@/lib/api'
import { musicTitle } from './music-job'

export function MusicVPNDialog({
    job,
    close,
    approve,
}: {
    job: MusicJob | null
    close: () => void
    approve: (id: string) => void
}) {
    return (
        <AlertDialog open={job !== null} onOpenChange={(open) => !open && close()}>
            <AlertDialogContent>
                <AlertDialogHeader>
                    <AlertDialogTitle>Run without the VPN?</AlertDialogTitle>
                    <AlertDialogDescription>
                        {job && <>The site can see your public IP address when you download {musicTitle(job)}.</>} Your
                        approval applies to one attempt for this job. Other jobs keep using the VPN.
                    </AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                    <AlertDialogCancel>Keep waiting</AlertDialogCancel>
                    <AlertDialogAction onClick={() => job && approve(job.id)}>Run without VPN</AlertDialogAction>
                </AlertDialogFooter>
            </AlertDialogContent>
        </AlertDialog>
    )
}
